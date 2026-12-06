package integration

import (
	"context"
	"strings"
	"testing"
	"time"
)

func setupGroup(t *testing.T) (*Store, context.Context) {
	t.Helper()
	s := open(t)
	ctx := context.Background()
	if _, err := s.CreateGroup(ctx, "team", "/ws"); err != nil {
		t.Fatal(err)
	}
	s.Join(ctx, "team", "ses_1", "session-1", "")
	s.Join(ctx, "team", "ses_2", "session-2", "")
	return s, ctx
}

func TestReservationConflictAndRelease(t *testing.T) {
	s, ctx := setupGroup(t)
	r, err := s.Reserve(ctx, "team", "ses_1", "internal/x.go", time.Minute)
	if err != nil || r.Path != "internal/x.go" {
		t.Fatalf("reserve: %+v %v", r, err)
	}
	if _, err := s.Reserve(ctx, "team", "ses_2", "internal/x.go", time.Minute); err == nil || !strings.Contains(err.Error(), "reserved by ses_1") {
		t.Fatalf("conflict not reported: %v", err)
	}
	// The owner can extend the lease.
	r2, err := s.Reserve(ctx, "team", "ses_1", "internal/x.go", 2*time.Minute)
	if err != nil || !r2.ExpiresAt.After(r.ExpiresAt) {
		t.Fatalf("extend: %+v %v", r2, err)
	}
	if err := s.Release(ctx, "team", "ses_2", "internal/x.go"); err == nil {
		t.Fatal("non-owner released the file")
	}
	if err := s.Release(ctx, "team", "ses_1", "internal/x.go"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reserve(ctx, "team", "ses_2", "internal/x.go", time.Minute); err != nil {
		t.Fatalf("released file not reservable: %v", err)
	}
}

func TestReservationExpiry(t *testing.T) {
	s, ctx := setupGroup(t)
	if _, err := s.Reserve(ctx, "team", "ses_1", "a.go", time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if n, err := s.ExpireReservations(ctx, time.Now().UTC()); err != nil || n != 1 {
		t.Fatalf("expire: %d %v", n, err)
	}
	if _, err := s.Reserve(ctx, "team", "ses_2", "a.go", time.Minute); err != nil {
		t.Fatalf("expired claim not reclaimed: %v", err)
	}
}

func TestReservationSecurity(t *testing.T) {
	s, ctx := setupGroup(t)
	for _, p := range []string{"", "/etc/passwd", "../outside", "a/../../b"} {
		if _, err := s.Reserve(ctx, "team", "ses_1", p, time.Minute); err == nil {
			t.Fatalf("unsafe path accepted: %q", p)
		}
	}
	if _, err := s.Reserve(ctx, "team", "ses_9", "ok.go", time.Minute); err == nil {
		t.Fatal("non-member reserved a file")
	}
}

func TestCheckWriteHash(t *testing.T) {
	s, ctx := setupGroup(t)
	if _, err := s.Reserve(ctx, "team", "ses_1", "b.go", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckWrite(ctx, "team", "ses_1", "b.go", "hash1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetContentHash(ctx, "team", "ses_1", "b.go", "hash1"); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckWrite(ctx, "team", "ses_1", "b.go", "hash1"); err != nil {
		t.Fatalf("unchanged file rejected: %v", err)
	}
	if err := s.CheckWrite(ctx, "team", "ses_1", "b.go", "hash2"); err == nil || !strings.Contains(err.Error(), "changed since") {
		t.Fatalf("changed file not detected: %v", err)
	}
	if err := s.CheckWrite(ctx, "team", "ses_2", "b.go", "hash1"); err == nil || !strings.Contains(err.Error(), "reserved by") {
		t.Fatalf("foreign write not blocked: %v", err)
	}
	if err := s.CheckWrite(ctx, "team", "ses_1", "unreserved.go", ""); err == nil {
		t.Fatal("unreserved write allowed")
	}
}

func TestReleaseAllAndActivity(t *testing.T) {
	s, ctx := setupGroup(t)
	s.Reserve(ctx, "team", "ses_1", "one.go", time.Minute)
	s.Reserve(ctx, "team", "ses_1", "two.go", time.Minute)
	s.Reserve(ctx, "team", "ses_2", "three.go", time.Minute)
	if n, err := s.ReleaseAll(ctx, "ses_1"); err != nil || n != 2 {
		t.Fatalf("release all: %d %v", n, err)
	}
	list, _ := s.Reservations(ctx, "team")
	if len(list) != 1 || list[0].SessionID != "ses_2" {
		t.Fatalf("reservations: %+v", list)
	}
	if err := s.RecordActivity(ctx, "team", "ses_2", "three.go", "edit", "updated parser"); err != nil {
		t.Fatal(err)
	}
	acts, err := s.Activity(ctx, "team", 10)
	if err != nil || len(acts) != 1 || acts[0].Action != "edit" || acts[0].Detail != "updated parser" {
		t.Fatalf("activity: %+v %v", acts, err)
	}
}
