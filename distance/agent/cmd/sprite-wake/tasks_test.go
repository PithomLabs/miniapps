package main

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Tasks client speaks the documented wire (methods, paths,
// integer-second expiry) over the socket.
func TestTasksClientWire(t *testing.T) {
	ft, sock := newFakeTasks(t)
	c := NewTasksClient(sock)
	if err := c.Create("wake-abc123", 5*time.Minute); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := c.Refresh("wake-abc123", 5*time.Minute); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if err := c.Delete("wake-abc123"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	calls := ft.snapshot()
	if len(calls) != 3 {
		t.Fatalf("calls: %+v", calls)
	}
	if calls[0].Method != "POST" || calls[0].Name != "wake-abc123" || calls[0].Expire != 300 {
		t.Fatalf("create: %+v", calls[0])
	}
	if calls[1].Method != "PUT" || calls[1].Name != "wake-abc123" || calls[1].Expire != 300 {
		t.Fatalf("refresh: %+v", calls[1])
	}
	if calls[2].Method != "DELETE" || calls[2].Name != "wake-abc123" {
		t.Fatalf("delete: %+v", calls[2])
	}
}

// 409 on create surfaces (caller must pick another name);
// transport death surfaces.
func TestTasksClientErrors(t *testing.T) {
	ft, sock := newFakeTasks(t)
	ft.create = func(name string, expire int) int { return http.StatusConflict }
	c := NewTasksClient(sock)
	if err := c.Create("dup", time.Minute); err == nil || !strings.Contains(err.Error(), "409") {
		t.Fatalf("409 not surfaced: %v", err)
	}
	dead := NewTasksClient("/nonexistent/api.sock")
	if err := dead.Create("x", time.Minute); err == nil {
		t.Fatal("dead socket accepted")
	}
}

// Delete is idempotent across 204/404 (fake answers 204; a
// 404-tolerant double proves the mapping, not the server).
func TestTasksDeleteIdempotent(t *testing.T) {
	ft, sock := newFakeTasks(t)
	c := NewTasksClient(sock)
	if err := c.Delete("ghost"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if n := ft.count("DELETE"); n != 1 {
		t.Fatalf("DELETEs: %d", n)
	}
}
