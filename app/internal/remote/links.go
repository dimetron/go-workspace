// Package remote connects the apps of two Macs: peer.go and links.go let another
// Mac use the workspaces of this one, and remotes.go uses those of another Mac.
package remote

import (
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go-workspace/app/internal/project"
	"go-workspace/app/internal/workspace"
)

// Links let the apps of other computers use the workspaces of this one. Each
// link has a secret of its own and works until it is revoked. The app listens
// on the network only while there is a link.
type Links struct {
	file    string // the list, without the secrets
	keyFile string // the private key and certificate that the links name
	handler http.Handler
	hub     hub
	Emit    func(event string, data any)

	mu       sync.Mutex
	saved    savedLinks
	server   *http.Server
	loopback bool   // the server listens on 127.0.0.1 only
	problem  string // why it does not listen
	uses     map[string]map[net.Conn]int
	stored   time.Time // when the times of use were last saved
}

type savedLinks struct {
	Computer string `json:"computer,omitempty"` // how others see this one
	Port     int    `json:"port,omitempty"`
	Links    []link `json:"links"`
}

type link struct {
	ID      string    `json:"id"`
	Address string    `json:"address"`
	Hash    string    `json:"hash"` // of the secret
	Created time.Time `json:"created"`
	Used    time.Time `json:"used,omitzero"`
	Shell   bool      `json:"shell,omitempty"` // it also gives terminals of the Mac itself
}

// Link is what the window shows about one.
type Link struct {
	ID      string    `json:"id"`
	Address string    `json:"address"`
	Created time.Time `json:"created"`
	Used    time.Time `json:"used,omitzero"`
	Active  bool      `json:"active"` // in use now
	Shell   bool      `json:"shell"`
}

// Sharing is the state of all links.
type Sharing struct {
	Computer  string         `json:"computer"`
	Problem   string         `json:"problem,omitempty"`
	Links     []Link         `json:"links"`
	Addresses []LocalAddress `json:"addresses"`
}

// LocalAddress is where other computers may reach this one.
type LocalAddress struct {
	Label   string `json:"label"`
	Address string `json:"address"`
}

// invitation is what the text of a link says.
type invitation struct {
	Version  int    `json:"v"`
	Computer string `json:"name"`
	Address  string `json:"address"` // host:port
	Cert     string `json:"cert"`    // SHA-256 of the certificate, so nobody can pose as this computer
	Key      string `json:"key"`     // ID.SECRET
}

const (
	linkScheme    = "go-workspace://pair?code="
	firstLinkPort = 47600
	saveUsesEvery = time.Minute
)

var (
	linkHost     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	computerName = regexp.MustCompile(`^[\pL\pN][\pL\pN ._'’-]{0,62}$`)
)

// NewLinks keeps its files in dir. Who has a link can use the workspaces of projects.
func NewLinks(dir string, projects *project.Projects) (*Links, error) {
	l := &Links{file: filepath.Join(dir, "links.json"), keyFile: filepath.Join(dir, "links.pem"),
		Emit: func(string, any) {}, uses: map[string]map[net.Conn]int{}}
	routes := http.NewServeMux()
	(&peer{projects, &l.hub, func() string { return l.Sharing().Computer }, l.givesShell}).handle(routes)
	l.handler = routes
	b, err := os.ReadFile(l.file)
	if err == nil {
		err = json.Unmarshal(b, &l.saved)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", l.file, err)
	}
	return l, nil
}

// Publish tells the connected apps about a change in a workspace.
func (l *Links) Publish(event string, data any) { l.hub.publish(event, data) }

// save needs l.mu.
func (l *Links) save() error {
	b, err := json.MarshalIndent(l.saved, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.file), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(l.file+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(l.file+".tmp", l.file)
}

// Sharing tells who can use the workspaces of this computer.
func (l *Links) Sharing() Sharing {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := Sharing{Computer: l.computer(), Problem: l.problem, Links: []Link{}, Addresses: localAddresses()}
	for _, k := range slices.Backward(l.saved.Links) { // the newest first
		s.Links = append(s.Links, Link{k.ID, k.Address, k.Created, k.Used, len(l.uses[k.ID]) > 0, k.Shell})
	}
	return s
}

// computer needs l.mu.
func (l *Links) computer() string {
	if l.saved.Computer != "" {
		return l.saved.Computer
	}
	name, _ := os.Hostname()
	name, _, _ = strings.Cut(name, ".")
	return cmp.Or(name, "computer")
}

// Rename changes how others see this computer.
func (l *Links) Rename(name string) error {
	if name = strings.TrimSpace(name); name != "" && !computerName.MatchString(name) {
		return errors.New("use letters, digits, spaces and . - _ for the name")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.saved.Computer = name // empty for the one that macOS has
	return l.save()
}

// Create makes a link that leads to this computer at address, and returns its
// text. Only the hash of its secret is kept, so it cannot be shown again.
func (l *Links) Create(address string) (string, error) {
	host, port, err := linkAddress(address)
	if err != nil {
		return "", err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	cert, err := l.certificate()
	if err != nil {
		return "", err
	}
	secret := rand.Text()
	k := link{ID: strings.ToLower(rand.Text()[:10]), Address: host, Hash: hashOf(secret), Created: time.Now()}
	before := l.saved.Links
	l.saved.Links = append(slices.Clone(before), k)
	err = l.listen()
	if err == nil {
		err = l.save()
	}
	if err != nil {
		l.saved.Links = before
		l.listen()
		return "", err
	}
	if port == "" {
		port = strconv.Itoa(l.saved.Port)
	}
	sum := sha256.Sum256(cert.Certificate[0])
	b, err := json.Marshal(invitation{peerVersion, l.computer(), net.JoinHostPort(host, port), hex.EncodeToString(sum[:]), k.ID + "." + secret})
	if err != nil {
		return "", err
	}
	return linkScheme + base64.RawURLEncoding.EncodeToString(b), nil
}

// Revoke ends a link, and what uses it now.
func (l *Links) Revoke(id string) error {
	l.mu.Lock()
	i := slices.IndexFunc(l.saved.Links, func(k link) bool { return k.ID == id })
	if i < 0 {
		l.mu.Unlock()
		return errors.New("this link was revoked already")
	}
	l.saved.Links = slices.Delete(l.saved.Links, i, i+1)
	for c := range l.uses[id] {
		c.Close()
	}
	delete(l.uses, id)
	err := errors.Join(l.save(), l.listen())
	l.mu.Unlock()
	l.Emit("links", nil)
	return err
}

// AllowShell decides whether a link also gives terminals of this Mac itself,
// outside every workspace. Taking it back ends those that are open: it cuts all
// connections of the link, and the other app connects again by itself.
func (l *Links) AllowShell(id string, on bool) error {
	l.mu.Lock()
	i := slices.IndexFunc(l.saved.Links, func(k link) bool { return k.ID == id })
	if i < 0 {
		l.mu.Unlock()
		return errors.New("this link was revoked already")
	}
	l.saved.Links[i].Shell = on
	if !on {
		for c := range l.uses[id] {
			c.Close()
		}
	}
	err := l.save()
	if err != nil {
		l.saved.Links[i].Shell = false // what is not saved is not given
	}
	l.mu.Unlock()
	l.Emit("links", nil)
	return err
}

type linkKey struct{}

// givesShell says whether the link that a request came through may open one.
func (l *Links) givesShell(r *http.Request) bool {
	id, _ := r.Context().Value(linkKey{}).(string)
	l.mu.Lock()
	defer l.mu.Unlock()
	return id != "" && slices.ContainsFunc(l.saved.Links, func(k link) bool { return k.ID == id && k.Shell })
}

// linkAddress takes HOST or HOST:PORT. The port is for a router or tunnel in
// between, and empty if it is that of the app.
func linkAddress(s string) (host, port string, err error) {
	s = strings.TrimSpace(s)
	host = strings.Trim(s, "[]")
	if h, p, err := net.SplitHostPort(s); err == nil {
		host, port = h, p
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return "", "", errors.New("a port is a number from 1 to 65535")
		}
	}
	if _, err := netip.ParseAddr(host); err != nil && !linkHost.MatchString(host) {
		return "", "", errors.New("enter an address, such as 192.168.1.20 or mac.example.com")
	}
	return host, port, nil
}

func localAddresses() []LocalAddress {
	found := []LocalAddress{}
	all, _ := net.Interfaces()
	for _, i := range all {
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err != nil || i.Flags&net.FlagUp == 0 || !p.Addr().Is4() || p.Addr().IsLoopback() || p.Addr().IsLinkLocalUnicast() {
				continue
			}
			label := i.Name
			switch {
			case netip.MustParsePrefix("100.64.0.0/10").Contains(p.Addr()):
				label = "Tailscale"
			case strings.HasPrefix(i.Name, "en"), strings.HasPrefix(i.Name, "eth"), strings.HasPrefix(i.Name, "wl"):
				label = "Local network"
			}
			found = append(found, LocalAddress{label, p.Addr().String()})
		}
	}
	slices.SortStableFunc(found, func(a, b LocalAddress) int {
		order := func(x LocalAddress) int {
			switch x.Label {
			case "Tailscale":
				return 0
			case "Local network":
				return 1
			}
			return 2
		}
		return order(a) - order(b)
	})
	return found
}

func hashOf(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

// certificate reads the certificate, or makes it. A new one ends all links.
func (l *Links) certificate() (tls.Certificate, error) {
	b, err := os.ReadFile(l.keyFile)
	if errors.Is(err, fs.ErrNotExist) {
		if b, err = newCertificate(); err == nil {
			err = os.MkdirAll(filepath.Dir(l.keyFile), 0o700)
		}
		if err == nil {
			err = os.WriteFile(l.keyFile, b, 0o600)
		}
	}
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.X509KeyPair(b, b)
}

func newCertificate() ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: workspace.AppName},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(50, 0, 0)}
	cert, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})...), nil
}

// Start listens if there are links.
func (l *Links) Start() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.listen(); err != nil {
		log.Print("links: ", err)
	}
}

func (l *Links) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.server != nil {
		l.server.Close()
		l.server = nil
	}
}

// listen starts or ends the server, as the links need it. It needs l.mu.
func (l *Links) listen() error {
	l.problem = ""
	loopback := !slices.ContainsFunc(l.saved.Links, func(k link) bool {
		a, err := netip.ParseAddr(k.Address)
		return err != nil || !a.IsLoopback()
	})
	if l.server != nil && (len(l.saved.Links) == 0 || loopback != l.loopback) {
		l.server.Close()
		l.server = nil
	}
	if len(l.saved.Links) == 0 || l.server != nil {
		return nil
	}
	cert, err := l.certificate()
	if err != nil {
		l.problem = err.Error()
		return err
	}
	host := ""
	if loopback {
		host = "127.0.0.1"
	}
	try := []int{l.saved.Port}
	if l.saved.Port == 0 { // later it must stay, as the links name it
		try = []int{firstLinkPort, firstLinkPort + 1, firstLinkPort + 2, 0}
	}
	var on net.Listener
	for _, port := range try {
		if on, err = net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port))); err == nil {
			break
		}
	}
	if err != nil {
		l.problem = fmt.Sprintf("other computers cannot connect: port %d is in use", l.saved.Port)
		return errors.New(l.problem)
	}
	l.saved.Port = on.Addr().(*net.TCPAddr).Port
	l.loopback = loopback
	l.server = &http.Server{Handler: l.guard(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 16 << 10,
		ErrorLog:    log.New(discardLog{}, "", 0), // strangers could fill the log
		ConnContext: func(ctx context.Context, c net.Conn) context.Context { return context.WithValue(ctx, connKey{}, c) }}
	// Terminals take the connection over, which HTTP/2 does not allow.
	go l.server.Serve(tls.NewListener(on, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13, NextProtos: []string{"http/1.1"}}))
	return nil
}

type discardLog struct{}

func (discardLog) Write(b []byte) (int, error) { return len(b), nil }

type connKey struct{}

// guard lets only those with a link pass.
func (l *Links) guard() http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		c, _ := r.Context().Value(connKey{}).(net.Conn)
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		id, ok := l.enter(token, c)
		if !ok {
			rw.WriteHeader(http.StatusUnauthorized)
			return
		}
		defer l.leave(id, c)
		l.handler.ServeHTTP(rw, r.WithContext(context.WithValue(r.Context(), linkKey{}, id)))
	})
}

func (l *Links) enter(token string, c net.Conn) (id string, ok bool) {
	id, secret, _ := strings.Cut(token, ".")
	l.mu.Lock()
	defer l.mu.Unlock()
	i := slices.IndexFunc(l.saved.Links, func(k link) bool { return k.ID == id })
	if i < 0 || subtle.ConstantTimeCompare([]byte(l.saved.Links[i].Hash), []byte(hashOf(secret))) != 1 {
		return "", false
	}
	l.saved.Links[i].Used = time.Now()
	if time.Since(l.stored) > saveUsesEvery {
		l.stored = time.Now()
		l.save() // it is only shown
	}
	if l.uses[id] == nil {
		l.uses[id] = map[net.Conn]int{}
		go l.Emit("links", nil)
	}
	l.uses[id][c]++
	return id, true
}

func (l *Links) leave(id string, c net.Conn) {
	l.mu.Lock()
	defer l.mu.Unlock()
	uses := l.uses[id]
	if uses == nil {
		return // revoked
	}
	if uses[c]--; uses[c] <= 0 {
		delete(uses, c)
	}
	if len(uses) == 0 {
		delete(l.uses, id)
		go l.Emit("links", nil)
	}
}

// --- the other side ---

// readLink checks the text of a link.
func readLink(text string) (invitation, error) {
	bad := errors.New("this link is not complete: copy all of it")
	code, ok := strings.CutPrefix(strings.TrimSpace(text), linkScheme)
	b, err := base64.RawURLEncoding.DecodeString(code)
	var i invitation
	if !ok || err != nil || json.Unmarshal(b, &i) != nil {
		return i, bad
	}
	if i.Version != peerVersion {
		return i, errors.New("this link is of another version of go-workspace: update both apps")
	}
	host, port, err := linkAddress(i.Address)
	if sum, serr := hex.DecodeString(i.Cert); err != nil || host == "" || port == "" || serr != nil || len(sum) != sha256.Size || !strings.Contains(i.Key, ".") || strings.ContainsAny(i.Key, "\r\n") {
		return i, bad
	}
	return i, nil
}

// linkTunnel leads to the app that made a link.
func linkTunnel(name, address, cert, key string) *tunnel {
	want, _ := hex.DecodeString(cert)
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 10 * time.Second}, Config: &tls.Config{
		MinVersion: tls.VersionTLS13,
		// Nobody signs these certificates. The link says which one it is.
		InsecureSkipVerify: true,
		VerifyConnection: func(s tls.ConnectionState) error {
			got := sha256.Sum256(s.PeerCertificates[0].Raw)
			if subtle.ConstantTimeCompare(got[:], want) != 1 {
				return errNeedsUser("another computer answers at the address of " + name + ": ask for a new link")
			}
			return nil
		},
	}}
	return &tunnel{key: key, dial: func(ctx context.Context) (net.Conn, error) { return d.DialContext(ctx, "tcp", address) }}
}

// linkFailed explains why a link leads nowhere.
func linkFailed(name, address string, err error) error {
	if needs := errNeedsUser(""); errors.As(err, &needs) {
		return needs
	}
	return errors.New(name + " cannot be reached at " + address + ": is go-workspace open there, and on the same network?")
}
