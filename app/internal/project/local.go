package project

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	_ "modernc.org/sqlite" // SQLite in Go, without C
)

// LocalID is the list of tasks that is always there. It belongs to no
// repository, and no repository can have this ID.
const LocalID = "~local"

const localName = "Local tasks"

// localList is that list, in an SQLite database on this Mac. It opens with the
// first use, so that a damaged file does not keep the app from starting.
type localList struct {
	file string
	mu   sync.Mutex
	db   *sql.DB
}

// localSchema has one step for each version of the database.
var localSchema = []string{`
CREATE TABLE tasks (
	id        INTEGER PRIMARY KEY,
	position  INTEGER NOT NULL,
	title     TEXT NOT NULL,
	notes     TEXT NOT NULL DEFAULT '',
	state     TEXT NOT NULL CHECK (state IN ('todo', 'doing', 'review', 'done')),
	milestone INTEGER NOT NULL DEFAULT 0,
	branch    TEXT NOT NULL DEFAULT '',
	workspace TEXT NOT NULL DEFAULT ''
);
CREATE TABLE milestones (
	id       INTEGER PRIMARY KEY,
	position INTEGER NOT NULL,
	name     TEXT NOT NULL,
	due      TEXT NOT NULL DEFAULT ''
);
CREATE TABLE last (id INTEGER NOT NULL);
INSERT INTO last VALUES (0);
`}

// open needs l.mu.
func (l *localList) open() (*sql.DB, error) {
	if l.db != nil {
		return l.db, nil
	}
	if err := os.MkdirAll(filepath.Dir(l.file), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(l.file, os.O_CREATE|os.O_RDWR, 0o600) // SQLite would let others read it
	if err != nil {
		return nil, err
	}
	f.Close()
	at := filepath.ToSlash(l.file)
	if !strings.HasPrefix(at, "/") {
		at = "/" + at // C:/Users on Windows
	}
	name := url.URL{Scheme: "file", Path: at, RawQuery: "_pragma=busy_timeout(5000)&_txlock=immediate"}
	db, err := sql.Open("sqlite", name.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	l.db = db
	return db, nil
}

func migrate(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > len(localSchema) {
		return errors.New("a newer version of the app has made it")
	}
	for _, step := range localSchema[version:] {
		if _, err := tx.Exec(step); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", len(localSchema))); err != nil {
		return err
	}
	return tx.Commit()
}

// change edits the list and saves what is different. If either fails, nothing
// changes. Without edit it only reads.
func (l *localList) change(edit func(*Repository) error) (Repository, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r, err := l.transact(edit)
	if refused, ok := errors.AsType[editError](err); ok {
		return Repository{}, refused.error
	}
	if err != nil {
		return Repository{}, fmt.Errorf("the local tasks in %s: %w", l.file, err)
	}
	return r, nil
}

// editError says what is wrong with a change, and not with the database.
type editError struct{ error }

func (l *localList) transact(edit func(*Repository) error) (Repository, error) {
	db, err := l.open()
	if err != nil {
		return Repository{}, err
	}
	tx, err := db.Begin()
	if err != nil {
		return Repository{}, err
	}
	defer tx.Rollback()
	old, err := readLocal(tx)
	if err != nil || edit == nil {
		return old, err
	}
	r := old.clone()
	if err := edit(&r); err != nil {
		return Repository{}, editError{err}
	}
	if err := writeLocal(tx, old, r); err != nil {
		return Repository{}, err
	}
	return r, tx.Commit()
}

func readLocal(tx *sql.Tx) (Repository, error) {
	r := Repository{ID: LocalID, Name: localName, Local: true, Tasks: []Task{}, Milestones: []Milestone{}}
	if err := tx.QueryRow("SELECT id FROM last").Scan(&r.LastID); err != nil {
		return r, err
	}
	rows, err := tx.Query("SELECT id, title, notes, state, milestone, branch, workspace FROM tasks ORDER BY position")
	if err != nil {
		return r, err
	}
	defer rows.Close()
	for rows.Next() {
		var t Task
		if err := rows.Scan(&t.ID, &t.Title, &t.Notes, &t.State, &t.Milestone, &t.Branch, &t.Workspace); err != nil {
			return r, err
		}
		r.Tasks = append(r.Tasks, t)
	}
	if err := rows.Err(); err != nil {
		return r, err
	}
	more, err := tx.Query("SELECT id, name, due FROM milestones ORDER BY position")
	if err != nil {
		return r, err
	}
	defer more.Close()
	for more.Next() {
		var m Milestone
		if err := more.Scan(&m.ID, &m.Name, &m.Due); err != nil {
			return r, err
		}
		r.Milestones = append(r.Milestones, m)
	}
	return r, more.Err()
}

// writeLocal saves the rows that are not as before.
func writeLocal(tx *sql.Tx, old, r Repository) error {
	var failed error
	do := func(query string, args ...any) {
		if failed == nil {
			_, failed = tx.Exec(query, args...)
		}
	}
	type placed[T any] struct {
		at  int
		row T
	}
	tasks := map[int]placed[Task]{}
	for i, t := range old.Tasks {
		tasks[t.ID] = placed[Task]{i, t}
	}
	for i, t := range r.Tasks {
		if tasks[t.ID] != (placed[Task]{i, t}) {
			do("INSERT OR REPLACE INTO tasks (id, position, title, notes, state, milestone, branch, workspace) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
				t.ID, i, t.Title, t.Notes, t.State, t.Milestone, t.Branch, t.Workspace)
		}
		delete(tasks, t.ID)
	}
	for id := range tasks {
		do("DELETE FROM tasks WHERE id = ?", id)
	}
	milestones := map[int]placed[Milestone]{}
	for i, m := range old.Milestones {
		milestones[m.ID] = placed[Milestone]{i, m}
	}
	for i, m := range r.Milestones {
		if milestones[m.ID] != (placed[Milestone]{i, m}) {
			do("INSERT OR REPLACE INTO milestones (id, position, name, due) VALUES (?, ?, ?, ?)", m.ID, i, m.Name, m.Due)
		}
		delete(milestones, m.ID)
	}
	for id := range milestones {
		do("DELETE FROM milestones WHERE id = ?", id)
	}
	do("UPDATE last SET id = ?", r.LastID)
	return failed
}

// list is for the window, which shows what is wrong with the database.
func (l *localList) list() Repository {
	r, err := l.change(nil)
	if err != nil {
		r = Repository{ID: LocalID, Name: localName, Local: true, Tasks: []Task{}, Milestones: []Milestone{}, Problem: err.Error()}
	}
	return r
}
