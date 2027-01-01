//go:build linux

package gui

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/gogpu/gpucontext"
	"github.com/gogpu/ui/app"
	"github.com/rajveermalviya/go-wayland/wayland/client"
	xdg_shell "github.com/rajveermalviya/go-wayland/wayland/stable/xdg-shell"
	"golang.org/x/sys/unix"
)

type waylandWindow struct {
	display    *client.Display
	registry   *client.Registry
	shm        *client.Shm
	compositor *client.Compositor
	wm         *xdg_shell.WmBase
	seat       *client.Seat
	surface    *client.Surface
	xdgSurface *xdg_shell.Surface
	toplevel   *xdg_shell.Toplevel
	keyboard   *client.Keyboard
	pointer    *client.Pointer

	mu            sync.RWMutex
	width, height int
	closed        chan struct{}
	closeOnce     sync.Once
	pending       atomic.Bool
	failure       error
	buffers       sync.Map
	input         *x11Events
	mods          gpucontext.Modifiers
	px, py        float64
	button        uint32
	buttonState   uint32
}

type waylandBuffer struct {
	buffer  *client.Buffer
	fd      int
	mapping []byte
	once    sync.Once
}

func (b *waylandBuffer) release() {
	b.once.Do(func() { _ = b.buffer.Destroy(); _ = unix.Munmap(b.mapping); _ = unix.Close(b.fd) })
}

func (w *waylandWindow) Size() (int, int) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.width, w.height
}
func (w *waylandWindow) ScaleFactor() float64 { return 1 }
func (w *waylandWindow) setSize(width, height int) {
	if width < 1 || height < 1 {
		return
	}
	w.mu.Lock()
	changed := w.width != width || w.height != height
	w.width, w.height = width, height
	w.mu.Unlock()
	if changed {
		for _, fn := range w.input.resize {
			fn(width, height)
		}
	}
}
func (w *waylandWindow) RequestRedraw() { w.pending.Store(true) }
func (w *waylandWindow) closeWindow() {
	w.closeOnce.Do(func() {
		close(w.closed)
		if w.display != nil {
			_ = w.display.Context().Close()
		}
	})
}
func (w *waylandWindow) fail(err error) { w.mu.Lock(); w.failure = err; w.mu.Unlock(); w.closeWindow() }

func launchWayland(config *Config) error {
	display, err := client.Connect("")
	if err != nil {
		return fmt.Errorf("connect to Wayland: %w", err)
	}
	w := &waylandWindow{display: display, width: 800, height: 600, closed: make(chan struct{}), input: &x11Events{}}
	ctx := display.Context()
	display.SetErrorHandler(func(e client.DisplayErrorEvent) {
		objectID := uint32(0)
		if e.ObjectId != nil {
			objectID = e.ObjectId.ID()
		}
		w.fail(fmt.Errorf("wayland protocol error %d on object %d: %s", e.Code, objectID, e.Message))
	})
	registry, err := display.GetRegistry()
	if err != nil {
		_ = ctx.Close()
		return fmt.Errorf("get Wayland registry: %w", err)
	}
	w.registry = registry
	registry.SetGlobalHandler(func(e client.RegistryGlobalEvent) {
		switch e.Interface {
		case "wl_compositor":
			p := client.NewCompositor(ctx)
			if registry.Bind(e.Name, e.Interface, e.Version, p) == nil {
				w.compositor = p
			}
		case "wl_shm":
			p := client.NewShm(ctx)
			if registry.Bind(e.Name, e.Interface, e.Version, p) == nil {
				w.shm = p
			}
		case "xdg_wm_base":
			p := xdg_shell.NewWmBase(ctx)
			if registry.Bind(e.Name, e.Interface, e.Version, p) == nil {
				w.wm = p
				p.SetPingHandler(func(e xdg_shell.WmBasePingEvent) { _ = p.Pong(e.Serial) })
			}
		case "wl_seat":
			p := client.NewSeat(ctx)
			if registry.Bind(e.Name, e.Interface, e.Version, p) == nil {
				w.seat = p
				p.SetCapabilitiesHandler(w.handleSeatCapabilities)
			}
		}
	})
	if err := waylandRoundTrip(display); err != nil {
		_ = ctx.Close()
		return fmt.Errorf("read Wayland globals: %w", err)
	}
	if err := waylandRoundTrip(display); err != nil {
		_ = ctx.Close()
		return fmt.Errorf("finish Wayland registry discovery: %w", err)
	}
	if w.compositor == nil || w.shm == nil || w.wm == nil {
		_ = ctx.Close()
		return errors.New("wayland compositor does not provide wl_compositor, wl_shm, and xdg_wm_base")
	}
	surface, err := w.compositor.CreateSurface()
	if err != nil {
		_ = ctx.Close()
		return fmt.Errorf("create Wayland surface: %w", err)
	}
	w.surface = surface
	xsurface, err := w.wm.GetXdgSurface(surface)
	if err != nil {
		_ = ctx.Close()
		return fmt.Errorf("create xdg surface: %w", err)
	}
	w.xdgSurface = xsurface
	var ui *app.App
	xsurface.SetConfigureHandler(func(e xdg_shell.SurfaceConfigureEvent) {
		if err := xsurface.AckConfigure(e.Serial); err != nil {
			w.fail(fmt.Errorf("acknowledge Wayland configure: %w", err))
			return
		}
		w.pending.Store(true)
		if ui != nil {
			if err := w.draw(ui); err != nil {
				w.fail(err)
			}
		}
	})
	toplevel, err := xsurface.GetToplevel()
	if err != nil {
		_ = ctx.Close()
		return fmt.Errorf("create xdg toplevel: %w", err)
	}
	w.toplevel = toplevel
	toplevel.SetConfigureHandler(func(e xdg_shell.ToplevelConfigureEvent) {
		if e.Width > 0 && e.Height > 0 {
			w.setSize(int(e.Width), int(e.Height))
		}
	})
	toplevel.SetCloseHandler(func(xdg_shell.ToplevelCloseEvent) { w.closeWindow() })
	if err := toplevel.SetTitle("cairnbin CLI"); err != nil {
		_ = ctx.Close()
		return fmt.Errorf("set Wayland window title: %w", err)
	}
	if err := toplevel.SetAppId("cairnbin-cli"); err != nil {
		_ = ctx.Close()
		return fmt.Errorf("set Wayland app id: %w", err)
	}
	if err := surface.Commit(); err != nil {
		_ = ctx.Close()
		return fmt.Errorf("commit Wayland window: %w", err)
	}

	ui = app.New(app.WithWindowProvider(w), app.WithEventSource(w.input), app.WithTheme(newTheme(config.Theme)), app.WithRenderMode(app.RenderModeFrameworkManaged))
	state := &guiState{app: ui, config: config, close: w.closeWindow, saveConfig: true}
	if config.Server == "" {
		state.showSetup()
	} else {
		state.showList()
	}
	for {
		if err := ctx.Dispatch(); err != nil {
			ui.Window().Close()
			w.mu.RLock()
			failure := w.failure
			w.mu.RUnlock()
			wasClosed := false
			select {
			case <-w.closed:
				wasClosed = true
			default:
			}
			w.release()
			if failure != nil {
				return failure
			}
			if wasClosed {
				return nil
			}
			return fmt.Errorf("wayland event loop: %w", err)
		}
	}
}

func waylandRoundTrip(d *client.Display) error {
	cb, err := d.Sync()
	if err != nil {
		return err
	}
	done := false
	cb.SetDoneHandler(func(client.CallbackDoneEvent) { done = true })
	for !done {
		if err := d.Context().Dispatch(); err != nil {
			return err
		}
	}
	return cb.Destroy()
}

func (w *waylandWindow) handleSeatCapabilities(e client.SeatCapabilitiesEvent) {
	if e.Capabilities&uint32(client.SeatCapabilityPointer) != 0 && w.pointer == nil {
		p, err := w.seat.GetPointer()
		if err == nil {
			w.pointer = p
			p.SetEnterHandler(func(client.PointerEnterEvent) {
				for _, fn := range w.input.focus {
					fn(true)
				}
			})
			p.SetLeaveHandler(func(client.PointerLeaveEvent) {
				for _, fn := range w.input.focus {
					fn(false)
				}
			})
			p.SetMotionHandler(w.handlePointerMotion)
			p.SetButtonHandler(w.handlePointerButton)
			p.SetAxisHandler(w.handlePointerAxis)
		}
	}
	if e.Capabilities&uint32(client.SeatCapabilityKeyboard) != 0 && w.keyboard == nil {
		k, err := w.seat.GetKeyboard()
		if err == nil {
			w.keyboard = k
			k.SetKeyHandler(w.handleKeyboardKey)
			k.SetModifiersHandler(w.handleKeyboardModifiers)
			k.SetKeymapHandler(func(e client.KeyboardKeymapEvent) { _ = unix.Close(e.Fd) })
		}
	}
}
func (w *waylandWindow) handlePointerMotion(e client.PointerMotionEvent) {
	w.px, w.py = e.SurfaceX, e.SurfaceY
	for _, fn := range w.input.move {
		fn(w.px, w.py)
	}
}
func (w *waylandWindow) handlePointerButton(e client.PointerButtonEvent) {
	w.button, w.buttonState = e.Button, e.State
	b, ok := waylandButton(e.Button)
	if !ok {
		return
	}
	if e.State == uint32(client.PointerButtonStatePressed) {
		for _, fn := range w.input.press {
			fn(b, w.px, w.py)
		}
	} else {
		for _, fn := range w.input.release {
			fn(b, w.px, w.py)
		}
	}
}
func (w *waylandWindow) handlePointerAxis(e client.PointerAxisEvent) {
	dx, dy := float64(0), float64(0)
	if e.Axis == 0 {
		dx = e.Value / 10
	} else {
		dy = e.Value / 10
	}
	for _, fn := range w.input.scroll {
		fn(dx, dy)
	}
}
func (w *waylandWindow) handleKeyboardModifiers(e client.KeyboardModifiersEvent) {
	w.mods = 0
	if e.ModsDepressed&1 != 0 {
		w.mods |= gpucontext.ModShift
	}
	if e.ModsDepressed&4 != 0 {
		w.mods |= gpucontext.ModControl
	}
	if e.ModsDepressed&8 != 0 {
		w.mods |= gpucontext.ModAlt
	}
	if e.ModsDepressed&64 != 0 {
		w.mods |= gpucontext.ModSuper
	}
	if e.ModsLocked&2 != 0 {
		w.mods |= gpucontext.ModCapsLock
	}
}
func (w *waylandWindow) handleKeyboardKey(e client.KeyboardKeyEvent) {
	key, text := waylandKey(e.Key, w.mods)
	if e.State == uint32(client.KeyboardKeyStatePressed) {
		for _, fn := range w.input.keyPress {
			fn(key, w.mods)
		}
		if text != "" {
			for _, fn := range w.input.text {
				fn(text)
			}
		}
	} else {
		for _, fn := range w.input.keyRelease {
			fn(key, w.mods)
		}
	}
}
func waylandButton(code uint32) (gpucontext.MouseButton, bool) {
	switch code {
	case 0x110:
		return gpucontext.MouseButtonLeft, true
	case 0x111:
		return gpucontext.MouseButtonRight, true
	case 0x112:
		return gpucontext.MouseButtonMiddle, true
	case 0x113:
		return gpucontext.MouseButton4, true
	case 0x114:
		return gpucontext.MouseButton5, true
	}
	return 0, false
}
func waylandKey(code uint32, mods gpucontext.Modifiers) (gpucontext.Key, string) {
	letters := map[uint32]byte{16: 'q', 17: 'w', 18: 'e', 19: 'r', 20: 't', 21: 'y', 22: 'u', 23: 'i', 24: 'o', 25: 'p', 30: 'a', 31: 's', 32: 'd', 33: 'f', 34: 'g', 35: 'h', 36: 'j', 37: 'k', 38: 'l', 44: 'z', 45: 'x', 46: 'c', 47: 'v', 48: 'b', 49: 'n', 50: 'm'}
	if ch, ok := letters[code]; ok {
		if mods.HasShift() != (mods&gpucontext.ModCapsLock != 0) {
			ch -= 32
		}
		return gpucontext.KeyA + gpucontext.Key(ch-'a'), string(ch)
	}
	if code >= 2 && code <= 10 {
		ch := byte('1' + code - 2)
		if mods.HasShift() {
			shift := "!@#$%^&*("
			ch = shift[code-2]
		}
		return gpucontext.Key1 + gpucontext.Key(code-2), string(ch)
	}
	if code == 11 {
		if mods.HasShift() {
			return gpucontext.Key0, ")"
		}
		return gpucontext.Key0, "0"
	}
	switch code {
	case 1:
		return gpucontext.KeyEscape, ""
	case 14:
		return gpucontext.KeyBackspace, ""
	case 15:
		return gpucontext.KeyTab, ""
	case 28:
		return gpucontext.KeyEnter, ""
	case 57:
		return gpucontext.KeySpace, " "
	case 103:
		return gpucontext.KeyUp, ""
	case 108:
		return gpucontext.KeyDown, ""
	case 105:
		return gpucontext.KeyLeft, ""
	case 106:
		return gpucontext.KeyRight, ""
	case 110:
		return gpucontext.KeyInsert, ""
	case 111:
		return gpucontext.KeyDelete, ""
	case 12:
		if mods.HasShift() {
			return gpucontext.KeyMinus, "_"
		}
		return gpucontext.KeyMinus, "-"
	case 13:
		if mods.HasShift() {
			return gpucontext.KeyEqual, "+"
		}
		return gpucontext.KeyEqual, "="
	case 26:
		if mods.HasShift() {
			return gpucontext.KeyLeftBracket, "{"
		}
		return gpucontext.KeyLeftBracket, "["
	case 27:
		if mods.HasShift() {
			return gpucontext.KeyRightBracket, "}"
		}
		return gpucontext.KeyRightBracket, "]"
	case 39:
		if mods.HasShift() {
			return gpucontext.KeySemicolon, ":"
		}
		return gpucontext.KeySemicolon, ";"
	case 40:
		if mods.HasShift() {
			return gpucontext.KeyApostrophe, "\""
		}
		return gpucontext.KeyApostrophe, "'"
	case 41:
		if mods.HasShift() {
			return gpucontext.KeyGrave, "~"
		}
		return gpucontext.KeyGrave, "`"
	case 43:
		if mods.HasShift() {
			return gpucontext.KeyBackslash, "|"
		}
		return gpucontext.KeyBackslash, "\\"
	case 51:
		if mods.HasShift() {
			return gpucontext.KeyComma, "<"
		}
		return gpucontext.KeyComma, ","
	case 52:
		if mods.HasShift() {
			return gpucontext.KeyPeriod, ">"
		}
		return gpucontext.KeyPeriod, "."
	case 53:
		if mods.HasShift() {
			return gpucontext.KeySlash, "?"
		}
		return gpucontext.KeySlash, "/"
	}
	return gpucontext.KeyUnknown, ""
}

func (w *waylandWindow) draw(ui *app.App) error {
	width, height := w.Size()
	if width < 1 || height < 1 {
		return nil
	}
	if !w.pending.Swap(false) {
		return w.queueFrame(ui)
	}
	img := renderGUIFrame(ui, width, height)
	stride := width * 4
	size := stride * height
	fd, err := unix.MemfdCreate("cairnbin-ui", unix.MFD_CLOEXEC)
	if err != nil {
		return fmt.Errorf("create Wayland shared buffer: %w", err)
	}
	if err := unix.Ftruncate(fd, int64(size)); err != nil {
		_ = unix.Close(fd)
		return fmt.Errorf("size Wayland shared buffer: %w", err)
	}
	mapping, err := unix.Mmap(fd, 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		_ = unix.Close(fd)
		return fmt.Errorf("map Wayland shared buffer: %w", err)
	}
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			r, g, b, a := img.At(x, y).RGBA()
			i := (y*width + x) * 4
			mapping[i] = byte(b >> 8)
			mapping[i+1] = byte(g >> 8)
			mapping[i+2] = byte(r >> 8)
			mapping[i+3] = byte(a >> 8)
		}
	}
	pool, err := w.shm.CreatePool(fd, int32(size))
	if err != nil {
		_ = unix.Munmap(mapping)
		_ = unix.Close(fd)
		return fmt.Errorf("create Wayland shared memory pool: %w", err)
	}
	buffer, err := pool.CreateBuffer(0, int32(width), int32(height), int32(stride), uint32(client.ShmFormatArgb8888))
	_ = pool.Destroy()
	if err != nil {
		_ = unix.Munmap(mapping)
		_ = unix.Close(fd)
		return fmt.Errorf("create Wayland shared buffer: %w", err)
	}
	resource := &waylandBuffer{buffer: buffer, fd: fd, mapping: mapping}
	w.buffers.Store(buffer.ID(), resource)
	buffer.SetReleaseHandler(func(client.BufferReleaseEvent) { w.buffers.Delete(buffer.ID()); resource.release() })
	if err := w.surface.Attach(buffer, 0, 0); err != nil {
		return fmt.Errorf("attach Wayland frame: %w", err)
	}
	if err := w.surface.Damage(0, 0, int32(width), int32(height)); err != nil {
		return fmt.Errorf("damage Wayland frame: %w", err)
	}
	if err := w.surface.Commit(); err != nil {
		return fmt.Errorf("commit Wayland frame: %w", err)
	}
	return w.queueFrame(ui)
}

func (w *waylandWindow) queueFrame(ui *app.App) error {
	callback, err := w.surface.Frame()
	if err != nil {
		return fmt.Errorf("request Wayland frame callback: %w", err)
	}
	callback.SetDoneHandler(func(client.CallbackDoneEvent) {
		_ = callback.Destroy()
		if w.pending.Load() {
			if err := w.draw(ui); err != nil {
				w.fail(err)
			}
		} else if err := w.queueFrame(ui); err != nil {
			w.fail(err)
		}
	})
	if err := w.surface.Commit(); err != nil {
		return fmt.Errorf("commit Wayland frame callback: %w", err)
	}
	return nil
}

func (w *waylandWindow) release() {
	w.buffers.Range(func(_, value any) bool { value.(*waylandBuffer).release(); return true })
	if w.keyboard != nil {
		_ = w.keyboard.Release()
	}
	if w.pointer != nil {
		_ = w.pointer.Release()
	}
	if w.toplevel != nil {
		_ = w.toplevel.Destroy()
	}
	if w.xdgSurface != nil {
		_ = w.xdgSurface.Destroy()
	}
	if w.surface != nil {
		_ = w.surface.Destroy()
	}
	if w.seat != nil {
		_ = w.seat.Release()
	}
	if w.wm != nil {
		_ = w.wm.Destroy()
	}
	if w.shm != nil {
		_ = w.shm.Destroy()
	}
	if w.compositor != nil {
		_ = w.compositor.Destroy()
	}
	if w.registry != nil {
		_ = w.registry.Destroy()
	}
	if w.display != nil {
		_ = w.display.Context().Close()
	}
}

var _ gpucontext.WindowProvider = (*waylandWindow)(nil)
var _ gpucontext.EventSource = (*x11Events)(nil)
