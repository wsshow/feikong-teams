package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	"fkteams/internal/app/config"
)

func TestDeviceLoginSessionAndCommit(t *testing.T) {
	var connected bool
	var starts, polls int
	var gate config.ExecutionGate
	d := NewDeviceLogin(func(context.Context) (DeviceChallenge, error) {
		starts++
		return DeviceChallenge{UserCode: "fixture", Expires: time.Now().Add(time.Minute), Poll: func(context.Context) (func() error, bool, error) {
			polls++
			return func() error { connected = true; return nil }, false, nil
		}}, nil
	}, func() bool { return connected }, func() error { connected = false; return nil }, &gate)
	ctx := context.Background()
	if s, err := d.Start(ctx, "a"); err != nil || s.State != "pending" {
		t.Fatal("failed to start")
	}
	if _, err := d.Start(ctx, "a"); err != nil || starts != 1 {
		t.Fatal("duplicate challenge")
	}
	if s, err := d.Check(ctx, "b", func() bool { return true }); err != nil || s.State != "inactive" || s.UserCode != "" || polls != 0 {
		t.Fatal("shared session challenge")
	}
	release := gate.Begin()
	if _, err := d.Check(ctx, "a", func() bool { return true }); !errors.Is(err, config.ErrExecutionsActive) || polls != 0 {
		t.Fatal("polled during active execution")
	}
	release()
	if _, err := d.Check(ctx, "a", func() bool { return false }); err == nil || connected {
		t.Fatal("saved after authentication changed")
	}
	if _, err := d.Start(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	if s, err := d.Check(ctx, "b", func() bool { return true }); err != nil || s.State != "connected" || !connected {
		t.Fatal("did not persist authorization")
	}
	if err := d.Logout(); err != nil || connected {
		t.Fatal("failed logout")
	}
}
func TestLoginNoticeClearsQR(t *testing.T) {
	var n LoginNotice
	n.Publish(LoginStatus{State: "pending", QRImage: "fixture"})
	n.Publish(LoginStatus{State: "connected"})
	if n.Status().QRImage != "" {
		t.Fatal("retained QR after confirmation")
	}
}
