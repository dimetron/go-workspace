package keychain

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"go-workspace/app/internal/cocoa"
)

// Keychain stores passwords in the login keychain, as generic passwords of
// one service. macOS lets only this app read them without asking.
type Keychain struct{ Service, Label string }

const (
	secDuplicate = -25299
	secNotFound  = -25300
)

var security struct {
	once         sync.Once
	err          error
	add, remove  func(query, result uintptr) int32
	update, copy func(query, result uintptr) int32
	str          map[string]objc.ID // the kSec... constants
}

func loadSecurity() error {
	s := &security
	s.once.Do(func() {
		lib, err := purego.Dlopen("/System/Library/Frameworks/Security.framework/Security", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
		if err != nil {
			s.err = err
			return
		}
		purego.RegisterLibFunc(&s.add, lib, "SecItemAdd")
		purego.RegisterLibFunc(&s.update, lib, "SecItemUpdate")
		purego.RegisterLibFunc(&s.copy, lib, "SecItemCopyMatching")
		var remove func(query uintptr) int32
		purego.RegisterLibFunc(&remove, lib, "SecItemDelete")
		s.remove = func(q, _ uintptr) int32 { return remove(q) }
		s.str = map[string]objc.ID{}
		for _, name := range []string{"kSecClass", "kSecClassGenericPassword", "kSecAttrService", "kSecAttrAccount",
			"kSecAttrLabel", "kSecValueData", "kSecReturnData", "kSecReturnAttributes", "kSecMatchLimit", "kSecMatchLimitAll"} {
			p, err := purego.Dlsym(lib, name)
			if err != nil {
				s.err = err
				return
			}
			s.str[name] = **(**objc.ID)(unsafe.Pointer(&p))
		}
	})
	return s.err
}

// query builds a dictionary that selects an item, or all of them if account
// is empty, with extra key and value pairs.
func (k Keychain) query(account string, extra ...objc.ID) objc.ID {
	d := objc.ID(objc.GetClass("NSMutableDictionary")).Send(objc.RegisterName("dictionary"))
	set := objc.RegisterName("setObject:forKey:")
	d.Send(set, security.str["kSecClassGenericPassword"], security.str["kSecClass"])
	d.Send(set, cocoa.NsString(k.Service), security.str["kSecAttrService"])
	if account != "" {
		d.Send(set, cocoa.NsString(account), security.str["kSecAttrAccount"])
	}
	for i := 0; i+1 < len(extra); i += 2 {
		d.Send(set, extra[i+1], extra[i])
	}
	return d
}

func yes() objc.ID {
	return objc.ID(objc.GetClass("NSNumber")).Send(objc.RegisterName("numberWithBool:"), true)
}

func (k Keychain) do(f func() int32) (err error) {
	if err := loadSecurity(); err != nil {
		return err
	}
	cocoa.Call(func() {
		if code := f(); code != 0 {
			err = fmt.Errorf("the keychain refused (error %d)", code)
			if code == secNotFound {
				err = errNoPassword
			}
		}
	})
	return err
}

func (k Keychain) Get(ssid string) (password string, err error) {
	err = k.do(func() int32 {
		var data objc.ID
		code := security.copy(uintptr(k.query(ssid, security.str["kSecReturnData"], yes())), uintptr(unsafe.Pointer(&data)))
		if code == 0 && data != 0 {
			n := objc.Send[uint](data, objc.RegisterName("length"))
			if n > 0 {
				password = string(unsafe.Slice(objc.Send[*byte](data, objc.RegisterName("bytes")), n))
			}
			data.Send(objc.RegisterName("release"))
		}
		return code
	})
	return password, err
}

func (k Keychain) Set(ssid, password string) error {
	return k.do(func() int32 {
		b := []byte(password)
		data := objc.ID(objc.GetClass("NSData")).Send(objc.RegisterName("dataWithBytes:length:"), unsafe.Pointer(unsafe.SliceData(b)), uint(len(b)))
		runtime.KeepAlive(b)
		code := security.add(uintptr(k.query(ssid, security.str["kSecValueData"], data,
			security.str["kSecAttrLabel"], cocoa.NsString(k.Label+": "+ssid))), 0)
		if code == secDuplicate {
			change := objc.ID(objc.GetClass("NSMutableDictionary")).Send(objc.RegisterName("dictionary"))
			change.Send(objc.RegisterName("setObject:forKey:"), data, security.str["kSecValueData"])
			code = security.update(uintptr(k.query(ssid)), uintptr(change))
		}
		return code
	})
}

func (k Keychain) Delete(ssid string) error {
	if ssid == "" {
		return errors.New("no network was named") // would match every item
	}
	return k.do(func() int32 { return security.remove(uintptr(k.query(ssid)), 0) })
}

func (k Keychain) List() (names []string, err error) {
	names = []string{}
	err = k.do(func() int32 {
		var items objc.ID
		code := security.copy(uintptr(k.query("", security.str["kSecReturnAttributes"], yes(),
			security.str["kSecMatchLimit"], security.str["kSecMatchLimitAll"])), uintptr(unsafe.Pointer(&items)))
		if code == 0 && items != 0 {
			for i := range objc.Send[uint](items, objc.RegisterName("count")) {
				item := items.Send(objc.RegisterName("objectAtIndex:"), i)
				if name := item.Send(objc.RegisterName("objectForKey:"), security.str["kSecAttrAccount"]); name != 0 {
					names = append(names, cocoa.GoString(name))
				}
			}
			items.Send(objc.RegisterName("release"))
		}
		return code
	})
	if errors.Is(err, errNoPassword) {
		err = nil
	}
	return names, err
}
