package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"pcwatch/internal/link"
)

func programDir() string {
	d, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		d = `C:\Program Files`
	}
	return filepath.Join(d, "PCWatch")
}

const exeName = "PCWatch Desktop.exe"

func hasService() bool { return len(serviceExe) > 0 }

// installed is true when this window runs from Program Files.
func installed() bool {
	me, err := os.Executable()
	return err != nil || !hasService() || strings.EqualFold(filepath.Dir(me), programDir())
}

// serviceThere is true once PCWatch is installed, running or not.
func serviceThere() bool {
	_, err := os.Stat(filepath.Join(programDir(), "pcwatch.exe"))
	return err == nil
}

var errDeclined = errors.New("cancelled")

// elevated starts a program as administrator, after Windows asks, and waits for it.
func elevated(exe string, show int32, args ...string) error {
	for i, a := range args {
		args[i] = syscall.EscapeArg(a)
	}
	info := struct {
		Size, Mask          uint32
		Wnd                 uintptr
		Verb, File, Params  uintptr
		Dir                 uintptr
		Show                int32
		_                   uint32
		Inst, IDList, Class uintptr
		Key                 uintptr
		HotKey              uint32
		_                   uint32
		Icon                uintptr
		Process             windows.Handle
	}{Mask: 0x40 | 0x100, Verb: wstr("runas"), File: wstr(exe), Params: wstr(strings.Join(args, " ")), Show: show}
	info.Size = uint32(unsafe.Sizeof(info))
	ok, _, err := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		if err == windows.ERROR_CANCELLED {
			return errDeclined
		}
		return err
	}
	if info.Process == 0 {
		return nil
	}
	defer windows.CloseHandle(info.Process)
	windows.WaitForSingleObject(info.Process, windows.INFINITE)
	var code uint32
	windows.GetExitCodeProcess(info.Process, &code)
	if code != 0 {
		return errors.New(`it didn't work. C:\ProgramData\PCWatch\pcwatch.log says why`)
	}
	return nil
}

// work runs something slow without freezing the window, and reports the result.
func (a *app) work(done string, f func() error) {
	if a.busy {
		return
	}
	a.busy, a.message = true, "Waiting for your approval..."
	go func() {
		err := f()
		a.w.do(func() {
			a.busy, a.message = false, done
			if errors.Is(err, errDeclined) {
				a.message = "Cancelled. Nothing was changed."
			} else if err != nil {
				a.message = "Sorry, " + err.Error() + "."
			}
			if err == nil { // after a cancel or an error, your changes stay so you can try again
				a.saved, a.games = nil, nil
			}
			page := a.page
			go a.fetch(page)
			a.wake()
		})
	}()
}

func (a *app) admin(done string, args ...string) {
	a.work(done, func() error { return elevated(filepath.Join(programDir(), "pcwatch.exe"), 0, args...) })
}

func (a *app) save() {
	if err := a.edit.Check(); err != nil {
		a.message = "Can't save: " + err.Error() + "."
		return
	}
	b, err := json.Marshal(a.edit)
	if err != nil {
		return
	}
	a.admin("Saved.", "set", base64.StdEncoding.EncodeToString(b))
}

func (a *app) password() {
	a.work("Done.", func() error { return elevated(filepath.Join(programDir(), "pcwatch.exe"), 1, "password") })
}

func (a *app) install() {
	a.work("PCWatch is up to date. You can open it from the desktop.", func() error {
		me, err := os.Executable()
		if err != nil {
			return err
		}
		return elevated(me, 1, "install")
	})
}

// runInstall is the part with administrator rights. The service comes from inside this very
// file, and is written straight to Program Files, where other programs can't swap it.
func runInstall(setup []string) error {
	dir := programDir()
	task := []string{"update"}
	if len(setup) == 2 {
		task = append([]string{"setup-from"}, setup...)
	} else if _, err := os.Stat(filepath.Join(os.Getenv("ProgramData"), "PCWatch", "config.json")); err != nil {
		return errors.New("PCWatch isn't set up yet. Open this app normally and follow the steps")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	fresh := filepath.Join(dir, "pcwatch-new.exe")
	if err := os.WriteFile(fresh, serviceExe, 0o755); err != nil {
		return err
	}
	defer os.Remove(fresh)
	cmd := exec.Command(fresh, task...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if out, err := cmd.CombinedOutput(); err != nil {
		l := strings.Split(strings.TrimSpace(string(out)), "\n")
		return errors.New(strings.TrimSpace(l[len(l)-1]))
	}
	me, err := os.Executable()
	if err != nil {
		return err
	}
	mine := filepath.Join(dir, exeName)
	if !strings.EqualFold(me, mine) {
		b, err := os.ReadFile(me)
		if err != nil {
			return err
		}
		os.Remove(mine + ".old")
		os.Rename(mine, mine+".old") // works even while the old window is open
		if err := os.WriteFile(mine, b, 0o755); err != nil {
			return err
		}
		os.Remove(mine + ".old")
	}
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_PublicDesktop, windows.FOLDERID_CommonPrograms} {
		p, err := windows.KnownFolderPath(id, 0)
		if err == nil {
			err = shortcut(mine, filepath.Join(p, "PCWatch.lnk"))
		}
		if err != nil {
			return fmt.Errorf("shortcut: %w", err)
		}
	}
	return nil
}

//go:uintptrescapes
func comCall(obj uintptr, method int, a ...uintptr) error {
	vt := *(*uintptr)(ptr(obj))
	fn := *(*uintptr)(ptr(vt + uintptr(method)*unsafe.Sizeof(vt)))
	if r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, a...)...); int32(r) < 0 {
		return fmt.Errorf("error 0x%x", uint32(r))
	}
	return nil
}

func shortcut(target, link string) error {
	windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED)
	clsid := windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iid := windows.GUID{Data1: 0x000214F9, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidFile := windows.GUID{Data1: 0x0000010b, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	var sl, pf uintptr
	if r, _, _ := windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&clsid)), 0, 1,
		uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&sl))); int32(r) < 0 {
		return fmt.Errorf("error 0x%x", uint32(r))
	}
	defer comCall(sl, 2)
	return errors.Join(comCall(sl, 20, wstr(target)), // SetPath
		comCall(sl, 7, wstr("PCWatch")),            // SetDescription
		comCall(sl, 9, wstr(filepath.Dir(target))), // SetWorkingDirectory
		func() error {
			if err := comCall(sl, 0, uintptr(unsafe.Pointer(&iidFile)), uintptr(unsafe.Pointer(&pf))); err != nil {
				return err
			}
			defer comCall(pf, 2)
			return comCall(pf, 6, wstr(link), 1) // IPersistFile::Save
		}())
}

var folderName [260]uint16 // Windows writes here while the dialog is open

func pickFolder(owner uintptr) string {
	windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED)
	shell := windows.NewLazySystemDLL("shell32.dll")
	bi := struct {
		Owner, Root uintptr
		Name, Title uintptr
		Flags       uint32
		_           uint32
		Fn, Param   uintptr
		Image       int32
		_           uint32
	}{Owner: owner, Name: uintptr(unsafe.Pointer(&folderName[0])), Title: wstr("Choose the folder that contains your games. Each subfolder counts as one game."), Flags: 0x41}
	id, _, _ := shell.NewProc("SHBrowseForFolderW").Call(uintptr(unsafe.Pointer(&bi)))
	if id == 0 {
		return ""
	}
	var path [1024]uint16
	shell.NewProc("SHGetPathFromIDListW").Call(id, uintptr(unsafe.Pointer(&path[0])))
	windows.CoTaskMemFree(ptr(id))
	return windows.UTF16ToString(path[:])
}

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "install" && hasService() {
		if err := runInstall(os.Args[2:]); err != nil {
			if os.Getenv("PCWATCH_QUIET") == "" {
				messageBox("PCWatch could not be installed: " + err.Error())
			} else {
				fmt.Fprintln(os.Stderr, err)
			}
			os.Exit(1)
		}
		return
	}
	a := newApp(link.Ask)
	if demo != nil {
		a.ask = demo
	}
	if demo == nil && hasService() && !serviceThere() {
		a.wiz = &wizard{first: true}
	}
	openWindow(a)
}

// demo replaces the service with made-up data in test builds only.
var demo func(link.Request, any) error
