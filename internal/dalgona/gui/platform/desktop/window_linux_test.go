//go:build gui && linux

package desktop

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/app"
	"github.com/godbus/dbus/v5"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

const desktopTestBusConfig = `<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN" "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:tmpdir=/tmp</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>
`

func startDesktopTestBus(t *testing.T) string {
	t.Helper()
	daemon, err := exec.LookPath("dbus-daemon")
	if err != nil {
		if os.Getenv("CI") == "true" {
			t.Fatalf("dbus-daemon is required in CI: %v", err)
		}
		t.Skip("dbus-daemon is not installed; the desktop window test needs a private session bus")
	}
	config := filepath.Join(t.TempDir(), "bus.conf")
	if err = os.WriteFile(config, []byte(desktopTestBusConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(daemon, "--config-file="+config, "--nofork", "--print-address")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	address, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(address)
}

type heldFileChooser struct {
	conn      *dbus.Conn
	requested chan *heldRequest
	closed    chan dbus.ObjectPath
}

type heldRequest struct {
	path    dbus.ObjectPath
	parent  string
	publish chan struct{}
	release chan string
	closed  chan dbus.ObjectPath
}

func (r *heldRequest) Close() *dbus.Error {
	r.closed <- r.path
	return nil
}

func (f *heldFileChooser) OpenFile(sender dbus.Sender, parent, _ string, options map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	var token string
	if err := options["handle_token"].Store(&token); err != nil {
		return "", dbus.MakeFailedError(err)
	}
	owner := strings.ReplaceAll(strings.TrimPrefix(string(sender), ":"), ".", "_")
	r := &heldRequest{
		path:   dbus.ObjectPath("/org/freedesktop/portal/desktop/request/" + owner + "/" + token),
		parent: parent, publish: make(chan struct{}), release: make(chan string, 1), closed: f.closed,
	}
	select {
	case f.requested <- r:
	case <-f.conn.Context().Done():
		return "", dbus.MakeFailedError(dbus.ErrClosed)
	}
	select {
	case <-r.publish:
	case <-f.conn.Context().Done():
		return "", dbus.MakeFailedError(dbus.ErrClosed)
	}
	if err := f.conn.Export(r, r.path, "org.freedesktop.portal.Request"); err != nil {
		return "", dbus.MakeFailedError(err)
	}
	go func() {
		select {
		case uri := <-r.release:
			_ = f.conn.Emit(r.path, "org.freedesktop.portal.Request.Response", uint32(0),
				map[string]dbus.Variant{"uris": dbus.MakeVariant([]string{uri})})
		case <-f.conn.Context().Done():
		}
	}()
	return r.path, nil
}

func dialogRig(t *testing.T) (*Window, *heldFileChooser) {
	t.Helper()
	address := startDesktopTestBus(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", address)
	t.Setenv("AT_SPI_BUS_ADDRESS", address)
	t.Setenv("DISPLAY", "")
	conn, err := dbus.Connect(address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	f := &heldFileChooser{conn: conn, requested: make(chan *heldRequest, 1), closed: make(chan dbus.ObjectPath, 2)}
	if err := conn.Export(f, "/org/freedesktop/portal/desktop", "org.freedesktop.portal.FileChooser"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.RequestName("org.freedesktop.portal.Desktop", dbus.NameFlagDoNotQueue); err != nil {
		t.Fatal(err)
	}
	return New(new(app.Window), platform.NewAccessibilityTree(4, nil)), f
}

func x11View() app.X11ViewEvent {
	return app.X11ViewEvent{Window: 0x4a00007}
}

func (f *heldFileChooser) request(t *testing.T) *heldRequest {
	return f.requestForParent(t, "x11:4a00007")
}

func (f *heldFileChooser) requestForParent(t *testing.T, parent string) *heldRequest {
	t.Helper()
	select {
	case r := <-f.requested:
		if r.parent != parent {
			t.Fatalf("expected a dialog for parent %q, got %q", parent, r.parent)
		}
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("the portal never received the dialog")
		return nil
	}
}

func requireDialogFile(t *testing.T, w *Window, req platform.DialogRequest, name string) {
	t.Helper()
	select {
	case got := <-w.DialogOutcomes():
		if got.Window != w.Generation() || got.Request.Title != req.Title || got.Err != nil || !slices.Equal(got.Result.Files, []string{name}) {
			t.Fatalf("outcome %+v, want %s from the current view", got, name)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the dialog outcome never arrived")
	}
}

func TestWindowDialogFollowsTheViewGeneration(t *testing.T) {
	w, chooser := dialogRig(t)
	attach := platform.DialogRequest{Kind: platform.DialogOpenFiles, Title: "Attach files"}
	if err := w.ShowDialog(attach); !errors.Is(err, ErrNoView) {
		t.Fatalf("dialog before a view: %v, want ErrNoView", err)
	}
	_ = w.HandleEvent(t.Context(), x11View())
	if err := w.ShowDialog(attach); err != nil {
		t.Fatal(err)
	}
	if err := w.ShowDialog(attach); !errors.Is(err, ErrDialogOpen) {
		t.Fatalf("second dialog: %v, want ErrDialogOpen", err)
	}
	r := chooser.request(t)
	close(r.publish)
	r.release <- "file:///home/u/a%20b.txt"
	requireDialogFile(t, w, attach, "/home/u/a b.txt")
}

func TestWindowDeliversDropsOnlyToTheirViewGeneration(t *testing.T) {
	address := startDesktopTestBus(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", address)
	t.Setenv("AT_SPI_BUS_ADDRESS", address)
	t.Setenv("DISPLAY", "")
	w := New(new(app.Window), platform.NewAccessibilityTree(4, nil))
	w.dropped(1, []string{"/before/any/view.png"}, nil)
	_ = w.HandleEvent(t.Context(), x11View())
	generation, _ := w.snapshot()
	w.dropped(generation, []string{"/tmp/a b.png", "/tmp/한글.png"}, nil)
	wantDeliveredDrop(t, w, []string{"/tmp/a b.png", "/tmp/한글.png"})
	w.dropped(generation, nil, platform.ErrNotLocalFile)
	pending := make(chan struct{})
	go func() {
		defer close(pending)
		w.dropped(generation, []string{"/tmp/pending.png"}, nil)
	}()
	_ = w.HandleEvent(t.Context(), app.X11ViewEvent{})
	select {
	case <-pending:
	case <-time.After(10 * time.Second):
		t.Fatal("ending the view did not release the drop that waited for a frame")
	}
	w.dropped(generation, []string{"/tmp/late.png"}, nil)
	if got := <-w.Drops(); !errors.Is(got.Err, platform.ErrNotLocalFile) || got.Files != nil {
		t.Fatalf("queued drop %+v, want the failed drop that was queued first", got)
	}
	select {
	case got := <-w.Drops():
		t.Fatalf("a drop reached an ended view: %+v", got)
	default:
	}
}

func TestWindowQueuedDropKeepsTheGenerationOfItsView(t *testing.T) {
	address := startDesktopTestBus(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", address)
	t.Setenv("AT_SPI_BUS_ADDRESS", address)
	t.Setenv("DISPLAY", "")
	w := New(new(app.Window), platform.NewAccessibilityTree(4, nil))
	_ = w.HandleEvent(t.Context(), x11View())
	first := w.Generation()
	w.dropped(first, []string{"/tmp/old view.png"}, nil)
	_ = w.HandleEvent(t.Context(), x11View())
	select {
	case got := <-w.Drops():
		if got.Window != first || w.Generation() == first {
			t.Fatalf("drop %+v read in generation %d, want the generation %d that queued it", got, w.Generation(), first)
		}
	default:
		t.Fatal("the drop queued before the new view was lost")
	}
}

func wantDeliveredDrop(t *testing.T, w *Window, files []string) {
	t.Helper()
	select {
	case got := <-w.Drops():
		if got.Err != nil || !slices.Equal(got.Files, files) {
			t.Fatalf("drop %+v, want the two files in order", got)
		}
	default:
		t.Fatal("a drop on the current view was not delivered")
	}
}

func TestWindowGenerationAdvancesWithEachValidView(t *testing.T) {
	address := startDesktopTestBus(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", address)
	t.Setenv("AT_SPI_BUS_ADDRESS", address)
	t.Setenv("DISPLAY", "")
	w := New(new(app.Window), platform.NewAccessibilityTree(4, nil))
	var got []platform.Generation
	for _, view := range []app.ViewEvent{nil, x11View(), app.X11ViewEvent{}, x11View()} {
		if view != nil {
			_ = w.HandleEvent(t.Context(), view)
		}
		got = append(got, w.Generation())
	}
	if want := []platform.Generation{0, 1, 1, 2}; !slices.Equal(got, want) {
		t.Fatalf("generations %v, want %v: only a valid view starts a new generation", got, want)
	}
}

func (f *heldFileChooser) checkLateClose(t *testing.T, r *heldRequest, done <-chan struct{}) {
	t.Helper()
	close(r.publish)
	select {
	case path := <-f.closed:
		if path != r.path {
			t.Fatalf("closed request %q, want %q", path, r.path)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("closing the window did not close the portal request")
	}
	r.release <- "file:///home/u/stale.txt"
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the previous dialog did not finish")
	}
}

func TestWindowCloseCancelsItsDialog(t *testing.T) {
	w, chooser := dialogRig(t)
	_ = w.HandleEvent(t.Context(), x11View())
	if err := w.ShowDialog(platform.DialogRequest{Kind: platform.DialogChooseFolder, Title: "Choose workspace folder"}); err != nil {
		t.Fatal(err)
	}
	first := chooser.request(t)
	_ = w.HandleEvent(t.Context(), app.X11ViewEvent{})
	chooser.checkLateClose(t, first, w.dialogDone)
	select {
	case got := <-w.DialogOutcomes():
		t.Fatalf("a dialog outcome reached a closed window: %+v", got)
	default:
	}
}

func TestWindowDialogNewGenerationWhileOldHandleHeld(t *testing.T) {
	w, chooser := dialogRig(t)
	_ = w.HandleEvent(t.Context(), x11View())
	if err := w.ShowDialog(platform.DialogRequest{Kind: platform.DialogOpenFiles, Title: "First"}); err != nil {
		t.Fatal(err)
	}
	first, done := chooser.request(t), w.dialogDone
	_ = w.HandleEvent(t.Context(), app.X11ViewEvent{})
	_ = w.HandleEvent(t.Context(), x11View())
	req := platform.DialogRequest{Kind: platform.DialogOpenFiles, Title: "Second"}
	if err := w.ShowDialog(req); err != nil {
		t.Fatalf("replacement generation dialog blocked by held old handle: %v", err)
	}
	second := chooser.request(t)
	chooser.checkLateClose(t, first, done)
	if err := w.ShowDialog(req); !errors.Is(err, ErrDialogOpen) {
		t.Fatalf("old dialog unlocked the current dialog: %v", err)
	}
	close(second.publish)
	second.release <- "file:///home/u/request%202.txt"
	requireDialogFile(t, w, req, "/home/u/request 2.txt")
	select {
	case path := <-chooser.closed:
		t.Fatalf("unexpected extra close for request %q", path)
	default:
	}
}

func holdReplacementView(t *testing.T, w *Window) func() {
	t.Helper()
	first := w.Generation()
	w.native.mu.Lock()
	unlock := sync.OnceFunc(w.native.mu.Unlock)
	t.Cleanup(unlock)
	attached := make(chan struct{})
	go func() {
		defer close(attached)
		_ = w.HandleEvent(t.Context(), app.X11ViewEvent{Window: 0x4a00009})
	}()
	deadline := time.After(10 * time.Second)
	for w.Generation() == first {
		select {
		case <-deadline:
			t.Fatal("the replacement view never started a new generation")
		case <-time.After(time.Millisecond):
		}
	}
	return func() {
		unlock()
		select {
		case <-attached:
		case <-deadline:
			t.Fatal("the replacement view never finished attaching")
		}
	}
}

func TestWindowDialogWaitsForReplacementViewAttachment(t *testing.T) {
	w, chooser := dialogRig(t)
	_ = w.HandleEvent(t.Context(), x11View())
	if err := w.ShowDialog(platform.DialogRequest{Kind: platform.DialogOpenFiles, Title: "First"}); err != nil {
		t.Fatal(err)
	}
	first, done := chooser.request(t), w.dialogDone
	finish := holdReplacementView(t, w)
	req := platform.DialogRequest{Kind: platform.DialogOpenFiles, Title: "Replacement"}
	if err := w.ShowDialog(req); !errors.Is(err, ErrNoView) {
		t.Fatalf("dialog during attachment: %v, want ErrNoView", err)
	}
	finish()
	if err := w.ShowDialog(req); err != nil {
		t.Fatal(err)
	}
	second := chooser.requestForParent(t, "x11:4a00009")
	chooser.checkLateClose(t, first, done)
	if err := w.ShowDialog(req); !errors.Is(err, ErrDialogOpen) {
		t.Fatalf("old dialog unlocked the replacement: %v", err)
	}
	close(second.publish)
	second.release <- "file:///home/u/new.txt"
	requireDialogFile(t, w, req, "/home/u/new.txt")
	select {
	case got := <-w.DialogOutcomes():
		t.Fatalf("unexpected extra dialog outcome: %+v", got)
	case path := <-chooser.closed:
		t.Fatalf("unexpected extra close for request %q", path)
	default:
	}
}

func TestWindowPublishesDialogHandlesAtomically(t *testing.T) {
	address := startDesktopTestBus(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", address)
	t.Setenv("AT_SPI_BUS_ADDRESS", address)
	t.Setenv("DISPLAY", "")
	w := New(new(app.Window), platform.NewAccessibilityTree(4, nil))
	_ = w.HandleEvent(t.Context(), x11View())
	var racers sync.WaitGroup
	for range 16 {
		racers.Go(func() { _ = w.HandleEvent(t.Context(), x11View()) })
		racers.Go(func() {
			_ = w.ShowDialog(platform.DialogRequest{Kind: platform.DialogOpenFiles, Title: "Attach files"})
		})
	}
	racers.Wait()
	_ = w.HandleEvent(t.Context(), app.X11ViewEvent{})
	quiet := time.NewTimer(500 * time.Millisecond)
	defer quiet.Stop()
	for {
		select {
		case <-w.DialogOutcomes():
			quiet.Reset(500 * time.Millisecond)
		case <-quiet.C:
			return
		}
	}
}

type stalledX11 struct {
	path     string
	display  string
	listener *net.UnixListener
	release  chan struct{}
	atoms    atomic.Uint32
	served   sync.WaitGroup
}

func startStalledX11(t *testing.T) *stalledX11 {
	t.Helper()
	if err := os.MkdirAll("/tmp/.X11-unix", 0o777); err != nil {
		t.Skipf("the X socket directory is unavailable: %v", err)
	}
	for number := 400; number < 440; number++ {
		socket := fmt.Sprintf("/tmp/.X11-unix/X%d", number)
		if _, err := os.Stat(socket); err == nil {
			continue
		}
		if _, err := os.Stat(fmt.Sprintf("/tmp/.X%d-lock", number)); err == nil {
			continue
		}
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
		if err != nil {
			continue
		}
		server := &stalledX11{path: socket, display: fmt.Sprintf(":%d", number), listener: listener, release: make(chan struct{})}
		server.atoms.Store(0x200)
		t.Cleanup(func() {
			_ = listener.Close()
			server.served.Wait()
			_ = os.Remove(socket)
		})
		go server.serve()
		return server
	}
	t.Fatal("no free X display number for the stalled server")
	return nil
}

func (s *stalledX11) serve() {
	for {
		conn, err := s.listener.AcceptUnix()
		if err != nil {
			return
		}
		s.served.Go(func() {
			defer conn.Close()
			s.handshake(conn)
		})
	}
}

func (s *stalledX11) handshake(conn *net.UnixConn) {
	if !s.greet(conn) {
		return
	}
	var sequence uint16
	for {
		opcode, ok := readX11Frame(conn)
		if !ok {
			return
		}
		sequence++
		if !s.answer(conn, opcode, sequence) {
			return
		}
	}
}

func (s *stalledX11) greet(conn *net.UnixConn) bool {
	head := make([]byte, 12)
	if _, err := io.ReadFull(conn, head); err != nil {
		return false
	}
	extra := (int(binary.LittleEndian.Uint16(head[6:]))+3)&^3 + (int(binary.LittleEndian.Uint16(head[8:]))+3)&^3
	if _, err := io.CopyN(io.Discard, conn, int64(extra)); err != nil {
		return false
	}
	_, err := conn.Write(stalledX11Setup())
	return err == nil
}

func readX11Frame(conn *net.UnixConn) (byte, bool) {
	frame := make([]byte, 4)
	if _, err := io.ReadFull(conn, frame); err != nil {
		return 0, false
	}
	length := int(binary.LittleEndian.Uint16(frame[2:]))
	if length < 1 {
		return 0, false
	}
	if _, err := io.CopyN(io.Discard, conn, int64(4*(length-1))); err != nil {
		return 0, false
	}
	return frame[0], true
}

func (s *stalledX11) answer(conn *net.UnixConn, opcode byte, sequence uint16) bool {
	reply := make([]byte, 32)
	reply[0] = 1
	binary.LittleEndian.PutUint16(reply[2:], sequence)
	switch opcode {
	case 16:
		binary.LittleEndian.PutUint32(reply[8:], s.atoms.Add(1))
	case 40:
		<-s.release
		reply[1] = 1
		binary.LittleEndian.PutUint16(reply[12:], 11)
		binary.LittleEndian.PutUint16(reply[14:], 22)
	default:
		return false
	}
	_, err := conn.Write(reply)
	return err == nil
}

func stalledX11Setup() []byte {
	body := make([]byte, 72)
	binary.LittleEndian.PutUint32(body[4:], 0x04000000)
	binary.LittleEndian.PutUint32(body[8:], 0x001FFFFF)
	binary.LittleEndian.PutUint16(body[18:], 4096)
	body[20] = 1
	return append([]byte{1, 0, 11, 0, 0, 0, 18, 0}, body...)
}

func TestWindowOriginServesCachedGeometry(t *testing.T) {
	server := startStalledX11(t)
	t.Setenv("DISPLAY", server.display)
	native := newNative(nil, platform.NewAccessibilityTree(4, nil), nil)
	t.Cleanup(func() {
		select {
		case <-server.release:
		default:
			close(server.release)
		}
		if clipboard, ok := native.reader.(*platform.X11Clipboard); ok {
			_ = clipboard.Close()
		}
	})
	var lifetime platform.Lifetime
	generation, _ := lifetime.Begin(t.Context())
	if err := native.openClipboard(&lifetime, generation, x11View()); err != nil {
		t.Fatal(err)
	}
	origin := native.windowOrigin(0x25, generation)
	expectStalledOrigin(t, origin)
	close(server.release)
	waitCachedOrigin(t, origin)
	hammerCachedOrigin(t, origin)
}

func expectStalledOrigin(t *testing.T, origin func() image.Point) {
	t.Helper()
	done := make(chan image.Point, 1)
	go func() { done <- origin() }()
	select {
	case got := <-done:
		if got != (image.Point{}) {
			t.Fatalf("a stalled origin query returned %v, want the cached zero point", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a stalled X server blocked the screen-reader geometry query")
	}
}

func waitCachedOrigin(t *testing.T, origin func() image.Point) {
	t.Helper()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	poll := time.NewTimer(10 * time.Millisecond)
	defer poll.Stop()
	for {
		if got := origin(); got == image.Pt(11, 22) {
			return
		}
		poll.Reset(10 * time.Millisecond)
		select {
		case <-deadline.C:
			t.Fatal("the origin cache never received the asynchronous refresh")
		case <-poll.C:
		}
	}
}

func hammerCachedOrigin(t *testing.T, origin func() image.Point) {
	t.Helper()
	var burst sync.WaitGroup
	for range 16 {
		burst.Go(func() {
			if got := origin(); got != image.Pt(11, 22) {
				t.Errorf("a cached origin query returned %v, want (11,22)", got)
			}
		})
	}
	burst.Wait()
}
