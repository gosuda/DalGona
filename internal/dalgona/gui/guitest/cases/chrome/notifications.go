//go:build gui

package chrome

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"image"
	"slices"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/pointer"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type permission platform.NotificationPermission

type preference struct {
	*shell.NotificationRow
	saved []bool
}

func (p permission) Permission() platform.NotificationPermission {
	return platform.NotificationPermission(p)
}

func (p permission) Refresh(context.Context) (platform.NotificationPermission, error) {
	return p.Permission(), nil
}

func (permission) Request(context.Context) (platform.NotificationPermission, error) {
	return platform.PermissionUnavailable, fmt.Errorf("request desktop permission in gallery: %w", errors.ErrUnsupported)
}

func (permission) Send(context.Context, platform.Notification) error {
	return fmt.Errorf("send desktop notification in gallery: %w", errors.ErrUnsupported)
}

func (permission) OpenSettings() error {
	return fmt.Errorf("open system settings in gallery: %w", errors.ErrUnsupported)
}

func revealNotifications(t *testing.T, r *guitest.Rig) {
	t.Helper()
	connected(t, r)
	require(t, r.Until("Settings loaded", func() bool {
		save, ok := r.Button("Save")
		return ok && !save.Desc.Disabled
	}))
	r.Access.Find(t, "Settings", platform.RoleDialog)
	if r.Size.X > 320 && !r.Access.Find(t, "Notifications", platform.RoleCheckBox).Checked {
		t.Fatal("endpoint notifications were not enabled")
	}
	at := f32.Pt(float32(r.Size.X)/2, float32(r.Size.Y)/2)
	for range 2 {
		require(t, r.Input(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: at, Scroll: f32.Pt(0, 1000)}))
	}
}

func checkNotificationAction(t *testing.T, r *guitest.Rig, action string, body image.Rectangle) {
	t.Helper()
	if action != "" {
		n := r.Access.Find(t, action, platform.RoleButton)
		if n.Disabled || n.Bounds.Empty() || !n.Bounds.In(body) || n.Bounds.Max.X > notificationGutterLimit(t, r) {
			t.Fatalf("inaccessible notification action: %+v", n)
		}
	} else if r.HasLabel("Turn on") || r.HasLabel("Allow desktop notifications") || r.HasLabel("Open settings") {
		t.Fatal("unavailable notifications offered an unsupported action")
	}
}

func notificationBody(t *testing.T, r *guitest.Rig) image.Rectangle {
	t.Helper()
	top := 0
	for _, n := range r.Nodes {
		if (strings.HasPrefix(n.Desc.Label, "Thread: ") || strings.HasPrefix(n.Desc.Label, "Endpoint: ")) && n.Desc.Bounds.Max.Y > top {
			top = n.Desc.Bounds.Max.Y
		}
	}
	if top == 0 {
		t.Fatal("no thread or endpoint label above notifications")
	}
	return image.Rect(0, top, r.Size.X, r.Access.Find(t, "Close", platform.RoleButton).Bounds.Min.Y)
}

func notificationGutterLimit(t *testing.T, r *guitest.Rig) int {
	t.Helper()
	return r.Access.Find(t, "Close", platform.RoleButton).Bounds.Max.X - r.Metric.Dp(unit.Dp(theme.ScrollTrackWidth))
}

func checkNotificationFocus(t *testing.T, r *guitest.Rig, body image.Rectangle) {
	t.Helper()
	snapshot := r.Access.Tree.Snapshot()
	focused, ok := snapshot.Node(snapshot.Focus())
	if !ok || focused.Bounds.Empty() {
		t.Fatalf("no usable focus in notification settings: %v", snapshot.Focus())
	}
	outset := r.Metric.Dp(unit.Dp(theme.FocusOffset)) + r.Metric.Dp(unit.Dp(theme.FocusWidth))
	ring := focused.Bounds.Inset(-outset)
	if focused.Bounds.In(body) {
		if focused.Bounds.Max.X > notificationGutterLimit(t, r) {
			t.Fatalf("focused notification node exceeds gutter limit: %+v", focused)
		}
		if !ring.In(body) {
			t.Fatalf("focus ring outside notification body: %+v", ring)
		}
		return
	}
	footer := image.Rect(0, body.Max.Y-outset, r.Size.X, r.Size.Y)
	if !ring.In(footer) {
		t.Fatalf("focus ring outside notification footer: %+v", ring)
	}
}

func checkNotificationMessage(t *testing.T, r *guitest.Rig, message string, body image.Rectangle) {
	t.Helper()
	for _, n := range r.Nodes {
		if n.Desc.Label != message {
			continue
		}
		if n.Desc.Bounds.Empty() || !n.Desc.Bounds.In(body) || n.Desc.Bounds.Max.X > notificationGutterLimit(t, r) {
			t.Fatalf("notification message %q crosses body or track: %v", message, n.Desc.Bounds)
		}
		return
	}
	t.Fatalf("notification message not found: %q", message)
}

func notifications() []cases.Case {
	var out []cases.Case
	for _, tc := range []struct {
		state, step  string
		permission   platform.NotificationPermission
		text, action string
	}{
		{"off", "opt-in", platform.PermissionUndecided, "off", "Allow desktop notifications"},
		{"on", "turn-on", platform.PermissionGranted, "on", "Turn off"},
		{"blocked", "system-recovery", platform.PermissionDenied, "blocked in system settings", "Open settings"},
		{"unavailable", "read-only", platform.PermissionUnavailable, "unavailable on this system", ""},
	} {
		out = append(out, cases.Case{
			Component: 8, Route: "notifications", State: tc.state, Step: tc.step,
			Scene: guitest.Scene{Panel: "settings", Label: "Settings", Setup: func(f *guitest.Fixture) error {
				p := new(preference)
				p.NotificationRow = shell.NewAttention(permission(tc.permission), false, func(on bool) {
					p.saved = append(p.saved, on)
				}, nil).Row()
				f.Notifications = p
				f.Handlers["dalgona/settings/read"] = func(context.Context, jsontext.Value) (any, error) {
					return jsontext.Value(`{"version":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","settings":[{"key":"notifications","value":true,"options":[true,false]}]}`), nil
				}
				return emptyHistory(f)
			}},
			Exercise: func(t *testing.T, r *guitest.Rig) {
				revealNotifications(t, r)
				var saved []bool
				if tc.permission == platform.PermissionGranted {
					r.Access.Request(t, r.Access.Find(t, "Turn on", platform.RoleButton), platform.ActionActivate)
					saved = []bool{true}
				}
				message := "Desktop notifications are " + tc.text
				require(t, r.Wait(message))
				body := notificationBody(t, r)
				checkNotificationFocus(t, r, body)
				checkNotificationMessage(t, r, message, body)
				if got := r.Fixture.Notifications.(*preference).saved; !slices.Equal(got, saved) {
					t.Fatalf("saved desktop opt-in: %v, want %v", got, saved)
				}
				checkNotificationAction(t, r, tc.action, body)
				settings := r.View.Endpoints()[0].Settings
				if len(settings) != 1 || settings[0].Key != "notifications" || settings[0].Value != true {
					t.Fatalf("desktop preference changed endpoint settings: %+v", settings)
				}
			},
		})
	}
	return out
}
