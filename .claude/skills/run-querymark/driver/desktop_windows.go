package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
)

// call calls a function of user32.dll that returns 0 when it fails.
//
//go:uintptrescapes
func call(name string, args ...uintptr) (uintptr, error) {
	r, _, err := user32.NewProc(name).Call(args...)
	if r == 0 {
		return 0, fmt.Errorf("%s: %w", name, err)
	}
	return r, nil
}

func ptr[T any](p *T) uintptr { return uintptr(unsafe.Pointer(p)) }

// desktop is where the app's window opens: a desktop in a window station
// other than the user's. The window is a real one there, drawn by the same
// graphics driver, but it is on no screen, and the pointer, the keyboard
// focus and the clipboard are not the user's either.
type desktop struct {
	handle uintptr
	name   string // for starting programs on it
}

// entered is the desktop once enter has moved there.
var entered *desktop

// enter moves the calling thread, which must stay locked, to the desktop.
func enter() (*desktop, error) {
	if entered != nil {
		return entered, nil
	}
	const allAccess = 0x37F // WINSTA_ALL_ACCESS
	// Only an administrator may name a window station. Without a name, it
	// is the same one every time the user calls this.
	station, err := call("CreateWindowStationW", 0, 0, allAccess, 0)
	if err != nil {
		return nil, err
	}
	if _, err := call("SetProcessWindowStation", station); err != nil {
		return nil, err
	}
	d := &desktop{}
	name := windows.StringToUTF16Ptr("querymark")
	if d.handle, err = call("CreateDesktopW", ptr(name), 0, 0, 0, windows.GENERIC_ALL, 0); err != nil {
		return nil, err
	}
	if _, err := call("SetThreadDesktop", d.handle); err != nil {
		return nil, err
	}
	call("SetProcessDpiAwarenessContext", ^uintptr(3)) // positions in real pixels
	var buf [256]uint16
	const uoiName = 2
	if _, err := call("GetUserObjectInformationW", station, uoiName, ptr(&buf[0]), unsafe.Sizeof(buf), 0); err != nil {
		return nil, err
	}
	d.name = windows.UTF16ToString(buf[:]) + `\querymark`
	entered = d
	return d, nil
}

// start runs a program on the desktop, with what it writes going to log.
func (d *desktop) start(args, env []string, log windows.Handle) (windows.Handle, error) {
	// Let it inherit log and nothing else: holding on to this program's
	// own output would keep whoever reads that waiting until it ends.
	if err := windows.SetHandleInformation(log, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		return 0, err
	}
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return 0, err
	}
	defer attrs.Delete()
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&log), unsafe.Sizeof(log)); err != nil {
		return 0, err
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Desktop = windows.StringToUTF16Ptr(d.name)
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdOutput, si.StdErr = log, log
	var block []uint16
	for _, v := range env {
		block = append(block, windows.StringToUTF16(v)...)
	}
	block = append(block, 0)
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(nil, windows.StringToUTF16Ptr(windows.ComposeCommandLine(args)), nil, nil, true,
		windows.CREATE_UNICODE_ENVIRONMENT|windows.EXTENDED_STARTUPINFO_PRESENT, &block[0], nil, &si.StartupInfo, &pi); err != nil {
		return 0, err
	}
	windows.CloseHandle(pi.Thread)
	return pi.Process, nil
}

// clipboard is the text on the desktop's clipboard.
func clipboard() (string, error) {
	if _, err := call("OpenClipboard", 0); err != nil {
		return "", err
	}
	defer call("CloseClipboard")
	const unicodeText = 13
	h, err := call("GetClipboardData", unicodeText)
	if err != nil {
		return "", errors.New("nothing has been copied")
	}
	p, _, err := kernel32.NewProc("GlobalLock").Call(h)
	if p == 0 {
		return "", err
	}
	defer kernel32.NewProc("GlobalUnlock").Call(h)
	return windows.UTF16PtrToString(*(**uint16)(unsafe.Pointer(&p))), nil
}

// window is the app's window. Positions in it are in the app's own units,
// of which a screen at 200% fits two pixels in each.
type window struct {
	handle uintptr
	scale  float64
}

// find returns the window of process pid, or 0 if it has none yet.
func (d *desktop) find(pid uint32) (found uintptr) {
	each := windows.NewCallback(func(h, _ uintptr) uintptr {
		var owner uint32
		call("GetWindowThreadProcessId", h, ptr(&owner))
		var class, title [64]uint16
		call("GetClassNameW", h, ptr(&class[0]), 64)
		call("GetWindowTextW", h, ptr(&title[0]), 64)
		// GLFW, below Fyne, has a second window without the title.
		if owner == pid && strings.HasPrefix(windows.UTF16ToString(class[:]), "GLFW") && windows.UTF16ToString(title[:]) == "Querymark" {
			found = h
			return 0
		}
		return 1
	})
	call("EnumDesktopWindows", d.handle, each, 0)
	return found
}

const (
	wmClose       = 0x10
	wmKeyDown     = 0x100
	wmKeyUp       = 0x101
	wmChar        = 0x102
	wmMouseMove   = 0x200
	wmLeftDown    = 0x201
	wmLeftUp      = 0x202
	wmMouseWheel  = 0x20A
	leftIsDown    = 1   // MK_LBUTTON
	wheelNotch    = 120 // WHEEL_DELTA
	keyIsExtended = 1 << 24
	keyWasDown    = 3 << 30
)

// settle leaves the app time to act on what it was sent, and to draw it.
const settle = 80 * time.Millisecond

func (w *window) post(msg, wparam, lparam uintptr) error {
	_, err := call("PostMessageW", w.handle, msg, wparam, lparam)
	return err
}

func (w *window) move(x, y float64) error {
	defer time.Sleep(settle)
	return w.post(wmMouseMove, 0, w.at(x, y))
}

// at is a position as mouse messages have it.
func (w *window) at(x, y float64) uintptr {
	return uintptr(uint16(int16(x*w.scale))) | uintptr(uint16(int16(y*w.scale)))<<16
}

func (w *window) click(x, y float64) error {
	// Hover first, as a hand does. Windows then notices that the user's
	// pointer is elsewhere and says the pointer left, so say again where it
	// is just before pressing.
	if err := w.move(x, y); err != nil {
		return err
	}
	at := w.at(x, y)
	if err := errors.Join(w.post(wmMouseMove, 0, at), w.post(wmLeftDown, leftIsDown, at)); err != nil {
		return err
	}
	time.Sleep(40 * time.Millisecond)
	defer time.Sleep(settle)
	return errors.Join(w.post(wmMouseMove, leftIsDown, at), w.post(wmLeftUp, 0, at))
}

// wheel turns the wheel by notches, up if positive, over a position.
func (w *window) wheel(x, y float64, notches int) error {
	if err := w.move(x, y); err != nil {
		return err
	}
	turn := wheelNotch
	if notches < 0 {
		turn = -wheelNotch
	}
	for range max(notches, -notches) {
		if err := w.post(wmMouseWheel, uintptr(uint16(int16(turn)))<<16, 0); err != nil {
			return err
		}
		time.Sleep(15 * time.Millisecond)
	}
	time.Sleep(settle)
	return nil
}

// text types s.
func (w *window) text(s string) error {
	for _, u := range utf16.Encode([]rune(s)) {
		if err := w.post(wmChar, uintptr(u), 1); err != nil {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(settle)
	return nil
}

// Virtual key codes.
var (
	modifiers = map[string]byte{"shift": 0x10, "ctrl": 0x11, "alt": 0x12}
	keys      = map[string]byte{
		"backspace": 0x08, "tab": 0x09, "enter": 0x0D, "esc": 0x1B, "space": 0x20,
		"pageup": 0x21, "pagedown": 0x22, "end": 0x23, "home": 0x24, "left": 0x25, "up": 0x26, "right": 0x27, "down": 0x28,
		"delete": 0x2E,
	}
	// extended are the keys that the numeric keypad has too.
	extended = []byte{0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x28, 0x2E}
)

// key presses a key, such as down, a or ctrl+r, a number of times.
func (w *window) key(name string, times int) error {
	parts := strings.Split(strings.ToLower(name), "+")
	last := parts[len(parts)-1]
	code, ok := keys[last]
	if !ok {
		if len(last) != 1 || !(last[0] >= 'a' && last[0] <= 'z' || last[0] >= '0' && last[0] <= '9') {
			return fmt.Errorf("no key %q", last)
		}
		code = strings.ToUpper(last)[0]
	}
	var held []byte
	for _, m := range parts[:len(parts)-1] {
		mod, ok := modifiers[m]
		if !ok {
			return fmt.Errorf("no modifier %q", m)
		}
		held = append(held, mod)
	}
	if len(held) > 0 {
		release, err := w.hold(held)
		if err != nil {
			return err
		}
		defer release()
	}
	press := func(code byte, msg, flags uintptr) error {
		scan, _ := call("MapVirtualKeyW", uintptr(code), 0)
		if slices.Contains(extended, code) {
			flags |= keyIsExtended
		}
		return w.post(msg, uintptr(code), 1|scan<<16|flags)
	}
	for _, m := range held {
		if err := press(m, wmKeyDown, 0); err != nil {
			return err
		}
		defer press(m, wmKeyUp, keyWasDown)
	}
	for range times {
		if err := press(code, wmKeyDown, 0); err != nil {
			return err
		}
		time.Sleep(25 * time.Millisecond)
		if err := press(code, wmKeyUp, keyWasDown); err != nil {
			return err
		}
		time.Sleep(25 * time.Millisecond)
	}
	time.Sleep(settle)
	return nil
}

// hold makes the window's thread see keys as held down until release is
// called: it asks Windows, which posting messages tells nothing.
func (w *window) hold(codes []byte) (release func(), err error) {
	var msg [64]byte
	call("PeekMessageW", ptr(&msg[0]), 0, 0, 0, 0) // makes this thread one that has a keyboard state
	me := uintptr(windows.GetCurrentThreadId())
	its, err := call("GetWindowThreadProcessId", w.handle, 0)
	if err != nil {
		return nil, err
	}
	if _, err := call("AttachThreadInput", me, its, 1); err != nil {
		return nil, err
	}
	var before [256]byte
	call("GetKeyboardState", ptr(&before[0]))
	state := before
	for _, c := range codes {
		state[c] = 0x80
	}
	if _, err := call("SetKeyboardState", ptr(&state[0])); err != nil {
		return nil, err
	}
	return func() {
		call("SetKeyboardState", ptr(&before[0]))
		call("AttachThreadInput", me, its, 0)
	}, nil
}

// resize gives the inside of the window a size.
func (w *window) resize(width, height float64) error {
	type rect struct{ left, top, right, bottom int32 }
	var inside, outside rect
	if _, err := call("GetClientRect", w.handle, ptr(&inside)); err != nil {
		return err
	}
	if _, err := call("GetWindowRect", w.handle, ptr(&outside)); err != nil {
		return err
	}
	frameW, frameH := outside.right-outside.left-inside.right, outside.bottom-outside.top-inside.bottom
	const keepPlaceAndOrder = 0x2 | 0x4 | 0x10 // SWP_NOMOVE, SWP_NOZORDER, SWP_NOACTIVATE
	defer time.Sleep(3 * settle)
	_, err := call("SetWindowPos", w.handle, 0, 0, 0,
		uintptr(int32(width*w.scale)+frameW), uintptr(int32(height*w.scale)+frameH), keepPlaceAndOrder)
	return err
}
