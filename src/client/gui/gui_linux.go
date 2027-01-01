//go:build linux

package gui

import (
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"strings"
	"sync"

	"github.com/gogpu/gg"
	"github.com/gogpu/gpucontext"
	"github.com/gogpu/ui/app"
	"github.com/gogpu/ui/render"
	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"

	"github.com/apimgr/cairnbin/src/common/display"
)

func IsGUIAvailable() bool {
	env := display.DetectDisplayEnv()
	return env.IsAutoDetectDisplayModeGUI() && (os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("DISPLAY") != "")
}

func LaunchGUI(config *Config) error {
	setUILang(config.Lang)
	SetAPIVersion(config.APIVersion)
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		if err := launchWayland(config); err == nil || os.Getenv("DISPLAY") == "" {
			return err
		}
	}
	return launchX11(config)
}

type x11Window struct {
	conn        *xgb.Conn
	window      xproto.Window
	gc          xproto.Gcontext
	wmProtocols xproto.Atom
	wmDelete    xproto.Atom
	mu          sync.RWMutex
	width       int
	height      int
	redraw      chan struct{}
	closed      chan struct{}
	events      chan xgb.Event
	closeOnce   sync.Once
}

func (w *x11Window) Size() (int, int) { w.mu.RLock(); defer w.mu.RUnlock(); return w.width, w.height }
func (w *x11Window) setSize(width, height int) {
	w.mu.Lock()
	w.width = width
	w.height = height
	w.mu.Unlock()
}
func (w *x11Window) ScaleFactor() float64 { return 1 }
func (w *x11Window) RequestRedraw() {
	select {
	case w.redraw <- struct{}{}:
	default:
	}
}
func (w *x11Window) closeWindow() { w.closeOnce.Do(func() { close(w.closed) }) }

type x11Events struct {
	mu                   sync.RWMutex
	keyPress, keyRelease []func(gpucontext.Key, gpucontext.Modifiers)
	text                 []func(string)
	move                 []func(float64, float64)
	press, release       []func(gpucontext.MouseButton, float64, float64)
	scroll               []func(float64, float64)
	resize               []func(int, int)
	focus                []func(bool)
}

func (e *x11Events) add(fn func()) { e.mu.Lock(); defer e.mu.Unlock(); fn() }
func (e *x11Events) OnKeyPress(fn func(gpucontext.Key, gpucontext.Modifiers)) {
	e.add(func() { e.keyPress = append(e.keyPress, fn) })
}
func (e *x11Events) OnKeyRelease(fn func(gpucontext.Key, gpucontext.Modifiers)) {
	e.add(func() { e.keyRelease = append(e.keyRelease, fn) })
}
func (e *x11Events) OnTextInput(fn func(string)) { e.add(func() { e.text = append(e.text, fn) }) }
func (e *x11Events) OnMouseMove(fn func(float64, float64)) {
	e.add(func() { e.move = append(e.move, fn) })
}
func (e *x11Events) OnMousePress(fn func(gpucontext.MouseButton, float64, float64)) {
	e.add(func() { e.press = append(e.press, fn) })
}
func (e *x11Events) OnMouseRelease(fn func(gpucontext.MouseButton, float64, float64)) {
	e.add(func() { e.release = append(e.release, fn) })
}
func (e *x11Events) OnScroll(fn func(float64, float64)) {
	e.add(func() { e.scroll = append(e.scroll, fn) })
}
func (e *x11Events) OnResize(fn func(int, int))                     { e.add(func() { e.resize = append(e.resize, fn) }) }
func (e *x11Events) OnFocus(fn func(bool))                          { e.add(func() { e.focus = append(e.focus, fn) }) }
func (*x11Events) OnIMECompositionStart(func())                     {}
func (*x11Events) OnIMECompositionUpdate(func(gpucontext.IMEState)) {}
func (*x11Events) OnIMECompositionEnd(func(string))                 {}

func launchX11(config *Config) error {
	conn, err := xgb.NewConnDisplay(os.Getenv("DISPLAY"))
	if err != nil {
		return fmt.Errorf("connect to X11: %w", err)
	}
	defer conn.Close()
	screen := xproto.Setup(conn).DefaultScreen(conn)
	if screen == nil {
		return errors.New("X11 server has no default screen")
	}
	windowID, err := xproto.NewWindowId(conn)
	if err != nil {
		return fmt.Errorf("allocate X11 window: %w", err)
	}
	gcID, err := xproto.NewGcontextId(conn)
	if err != nil {
		return fmt.Errorf("allocate X11 graphics context: %w", err)
	}
	width, height := uint16(800), uint16(600)
	mask := uint32(xproto.CwBackPixel | xproto.CwEventMask)
	values := []uint32{screen.WhitePixel, xproto.EventMaskExposure | xproto.EventMaskStructureNotify | xproto.EventMaskKeyPress | xproto.EventMaskKeyRelease | xproto.EventMaskButtonPress | xproto.EventMaskButtonRelease | xproto.EventMaskPointerMotion | xproto.EventMaskFocusChange}
	if err := xproto.CreateWindowChecked(conn, screen.RootDepth, windowID, screen.Root, 0, 0, width, height, 0, xproto.WindowClassInputOutput, screen.RootVisual, mask, values).Check(); err != nil {
		return fmt.Errorf("create X11 window: %w", err)
	}
	if err := xproto.CreateGCChecked(conn, gcID, xproto.Drawable(windowID), 0, nil).Check(); err != nil {
		return fmt.Errorf("create X11 graphics context: %w", err)
	}
	if err := setX11Title(conn, windowID, "cairnbin CLI"); err != nil {
		return err
	}
	wmProtocols, err := internX11(conn, "WM_PROTOCOLS")
	if err != nil {
		return err
	}
	wmDelete, err := internX11(conn, "WM_DELETE_WINDOW")
	if err != nil {
		return err
	}
	if err := xproto.ChangePropertyChecked(conn, xproto.PropModeReplace, windowID, wmProtocols, xproto.AtomAtom, 32, 1, u32bytes(uint32(wmDelete))).Check(); err != nil {
		return fmt.Errorf("register X11 close protocol: %w", err)
	}
	if err := xproto.MapWindowChecked(conn, windowID).Check(); err != nil {
		return fmt.Errorf("show X11 window: %w", err)
	}

	w := &x11Window{conn: conn, window: windowID, gc: gcID, wmProtocols: wmProtocols, wmDelete: wmDelete, width: int(width), height: int(height), redraw: make(chan struct{}, 1), closed: make(chan struct{}), events: make(chan xgb.Event, 32)}
	events := &x11Events{}
	ui := app.New(app.WithWindowProvider(w), app.WithEventSource(events), app.WithTheme(newTheme(config.Theme)), app.WithRenderMode(app.RenderModeFrameworkManaged))
	state := &guiState{app: ui, config: config, close: w.closeWindow, saveConfig: true}
	if config.Server == "" {
		state.showSetup()
	} else {
		state.showList()
	}
	w.RequestRedraw()
	go func() {
		for {
			ev, e := conn.WaitForEvent()
			if e != nil {
				w.closeWindow()
				return
			}
			if ev == nil {
				continue
			}
			select {
			case w.events <- ev:
			case <-w.closed:
				return
			}
		}
	}()
	for {
		select {
		case <-w.closed:
			ui.Window().Close()
			return nil
		case <-w.redraw:
			if err := drawX11Frame(w, ui); err != nil {
				return err
			}
		case ev := <-w.events:
			handleX11Event(w, events, ev)
			w.RequestRedraw()
		}
	}
}

func drawX11Frame(w *x11Window, ui *app.App) error {
	width, height := w.Size()
	if width < 1 || height < 1 {
		return nil
	}
	img := renderGUIFrame(ui, width, height)
	data := make([]byte, width*height*4)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			i := (y*width + x) * 4
			data[i] = byte(b >> 8)
			data[i+1] = byte(g >> 8)
			data[i+2] = byte(r >> 8)
		}
	}
	if err := xproto.PutImageChecked(w.conn, xproto.ImageFormatZPixmap, xproto.Drawable(w.window), w.gc, uint16(width), uint16(height), 0, 0, 0, 24, data).Check(); err != nil {
		return fmt.Errorf("present X11 frame: %w", err)
	}
	return nil
}

func renderGUIFrame(ui *app.App, width, height int) image.Image {
	dc := gg.NewContext(width, height)
	dc.SetColor(color.White)
	dc.Clear()
	ui.Window().Frame()
	ui.Window().DrawTo(render.NewCanvas(dc, width, height))
	return dc.Image()
}

func handleX11Event(w *x11Window, e *x11Events, event xgb.Event) {
	switch ev := event.(type) {
	case xproto.ExposeEvent:
		if ev.Count == 0 {
			w.RequestRedraw()
		}
	case xproto.ConfigureNotifyEvent:
		w.setSize(int(ev.Width), int(ev.Height))
		for _, fn := range e.resize {
			fn(int(ev.Width), int(ev.Height))
		}
	case xproto.MotionNotifyEvent:
		for _, fn := range e.move {
			fn(float64(ev.EventX), float64(ev.EventY))
		}
	case xproto.ButtonPressEvent:
		if ev.Detail >= 4 && ev.Detail <= 7 {
			dx, dy := float64(0), float64(0)
			if ev.Detail == 4 {
				dy = -1
			}
			if ev.Detail == 5 {
				dy = 1
			}
			if ev.Detail == 6 {
				dx = -1
			}
			if ev.Detail == 7 {
				dx = 1
			}
			for _, fn := range e.scroll {
				fn(dx, dy)
			}
			return
		}
		if b, ok := x11Button(byte(ev.Detail)); ok {
			for _, fn := range e.press {
				fn(b, float64(ev.EventX), float64(ev.EventY))
			}
		}
	case xproto.ButtonReleaseEvent:
		if b, ok := x11Button(byte(ev.Detail)); ok {
			for _, fn := range e.release {
				fn(b, float64(ev.EventX), float64(ev.EventY))
			}
		}
	case xproto.KeyPressEvent:
		key, text := x11Key(byte(ev.Detail), ev.State)
		mods := x11Mods(ev.State)
		for _, fn := range e.keyPress {
			fn(key, mods)
		}
		if text != "" {
			for _, fn := range e.text {
				fn(text)
			}
		}
	case xproto.KeyReleaseEvent:
		key, _ := x11Key(byte(ev.Detail), ev.State)
		for _, fn := range e.keyRelease {
			fn(key, x11Mods(ev.State))
		}
	case xproto.FocusInEvent:
		for _, fn := range e.focus {
			fn(true)
		}
	case xproto.FocusOutEvent:
		for _, fn := range e.focus {
			fn(false)
		}
	case xproto.ClientMessageEvent:
		if ev.Type == w.wmProtocols && ev.Format == 32 && ev.Data.Data32[0] == uint32(w.wmDelete) {
			w.closeWindow()
		}
	case xproto.DestroyNotifyEvent:
		w.closeWindow()
	}
}

func x11Button(code byte) (gpucontext.MouseButton, bool) {
	switch code {
	case 1:
		return gpucontext.MouseButtonLeft, true
	case 2:
		return gpucontext.MouseButtonMiddle, true
	case 3:
		return gpucontext.MouseButtonRight, true
	case 8:
		return gpucontext.MouseButton4, true
	case 9:
		return gpucontext.MouseButton5, true
	}
	return 0, false
}
func x11Mods(state uint16) gpucontext.Modifiers {
	var m gpucontext.Modifiers
	if state&xproto.ModMaskShift != 0 {
		m |= gpucontext.ModShift
	}
	if state&xproto.ModMaskControl != 0 {
		m |= gpucontext.ModControl
	}
	if state&xproto.ModMask1 != 0 {
		m |= gpucontext.ModAlt
	}
	if state&xproto.ModMask4 != 0 {
		m |= gpucontext.ModSuper
	}
	if state&xproto.ModMaskLock != 0 {
		m |= gpucontext.ModCapsLock
	}
	return m
}
func x11Key(code byte, state uint16) (gpucontext.Key, string) {
	var key gpucontext.Key
	text := ""
	if code >= 10 && code <= 19 {
		digits := "1234567890"
		d := digits[code-10]
		if d == '0' {
			key = gpucontext.Key0
		} else {
			key = gpucontext.Key1 + gpucontext.Key(d-'1')
		}
		text = string(d)
	}
	if code >= 24 && code <= 33 {
		text = "qwertyuiop"[code-24 : code-23]
	}
	if code >= 38 && code <= 46 {
		text = "asdfghjkl"[code-38 : code-37]
	}
	if code >= 52 && code <= 58 {
		text = "zxcvbnm"[code-52 : code-51]
	}
	if len(text) == 1 && text[0] >= 'a' && text[0] <= 'z' {
		key = gpucontext.KeyA + gpucontext.Key(text[0]-'a')
	}
	symbols := map[byte]struct {
		key          gpucontext.Key
		plain, shift string
	}{
		20: {gpucontext.KeyMinus, "-", "_"}, 21: {gpucontext.KeyEqual, "=", "+"}, 34: {gpucontext.KeyLeftBracket, "[", "{"}, 35: {gpucontext.KeyRightBracket, "]", "}"}, 47: {gpucontext.KeySemicolon, ";", ":"}, 48: {gpucontext.KeyApostrophe, "'", "\""}, 49: {gpucontext.KeyGrave, "`", "~"}, 51: {gpucontext.KeyBackslash, "\\", "|"}, 59: {gpucontext.KeyComma, ",", "<"}, 60: {gpucontext.KeyPeriod, ".", ">"}, 61: {gpucontext.KeySlash, "/", "?"},
	}
	if s, ok := symbols[code]; ok {
		key = s.key
		text = s.plain
		if state&xproto.ModMaskShift != 0 {
			text = s.shift
		}
	}
	switch code {
	case 9:
		key = gpucontext.KeyEscape
	case 22:
		key = gpucontext.KeyBackspace
	case 23:
		key = gpucontext.KeyTab
	case 36:
		key = gpucontext.KeyEnter
	case 65:
		key = gpucontext.KeySpace
		text = " "
	case 110:
		key = gpucontext.KeyHome
	case 115:
		key = gpucontext.KeyEnd
	case 111:
		key = gpucontext.KeyUp
	case 116:
		key = gpucontext.KeyDown
	case 113:
		key = gpucontext.KeyLeft
	case 114:
		key = gpucontext.KeyRight
	case 119:
		key = gpucontext.KeyDelete
	}
	shift := state&xproto.ModMaskShift != 0
	if key >= gpucontext.KeyA && key <= gpucontext.KeyZ && (shift != (state&xproto.ModMaskLock != 0)) {
		text = strings.ToUpper(text)
	}
	if key >= gpucontext.Key0 && key <= gpucontext.Key9 && shift {
		shifted := ")!@#$%^&*("
		if key == gpucontext.Key0 {
			text = ")"
		} else {
			text = string(shifted[key-gpucontext.Key0])
		}
	}
	return key, text
}

func internX11(conn *xgb.Conn, name string) (xproto.Atom, error) {
	cookie := xproto.InternAtom(conn, false, uint16(len(name)), name)
	reply, err := cookie.Reply()
	if err != nil {
		return 0, fmt.Errorf("intern X11 atom %s: %w", name, err)
	}
	return reply.Atom, nil
}
func setX11Title(conn *xgb.Conn, w xproto.Window, title string) error {
	atom, err := internX11(conn, "_NET_WM_NAME")
	if err != nil {
		return err
	}
	utf8, err := internX11(conn, "UTF8_STRING")
	if err != nil {
		return err
	}
	if err := xproto.ChangePropertyChecked(conn, xproto.PropModeReplace, w, atom, utf8, 8, uint32(len(title)), []byte(title)).Check(); err != nil {
		return fmt.Errorf("set X11 window title: %w", err)
	}
	legacy, err := internX11(conn, "WM_NAME")
	if err != nil {
		return err
	}
	if err := xproto.ChangePropertyChecked(conn, xproto.PropModeReplace, w, legacy, xproto.AtomString, 8, uint32(len(title)), []byte(title)).Check(); err != nil {
		return fmt.Errorf("set legacy X11 window title: %w", err)
	}
	return nil
}
func u32bytes(v uint32) []byte { b := make([]byte, 4); binary.LittleEndian.PutUint32(b, v); return b }

var _ gpucontext.WindowProvider = (*x11Window)(nil)
var _ gpucontext.EventSource = (*x11Events)(nil)
