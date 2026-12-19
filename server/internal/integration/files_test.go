package integration

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestContentHeadersAndRange(t *testing.T) {
	e := newEnv(t)
	a := e.signup("alice", true)
	f, _ := e.addFile(a, a.personalRoot(), "notes.txt", "0123456789")
	url := "/api/files/" + f.ID.String() + "/content"

	r := a.mustStatus(a.raw("GET", url, nil, nil), 200)
	h := r.Header
	if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Security-Policy") != "sandbox" ||
		!strings.HasPrefix(h.Get("Content-Disposition"), "inline") || string(r.Body) != "0123456789" {
		t.Fatalf("headers: %v body %q", h, r.Body)
	}

	r = a.mustStatus(a.raw("GET", url, nil, map[string]string{"Range": "bytes=2-4"}), http.StatusPartialContent)
	if string(r.Body) != "234" || r.Header.Get("Content-Range") != "bytes 2-4/10" {
		t.Fatalf("range: %q %v", r.Body, r.Header)
	}

	r = a.mustStatus(a.raw("GET", url+"?download=1", nil, nil), 200)
	if !strings.HasPrefix(r.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("download disposition: %q", r.Header.Get("Content-Disposition"))
	}
}

func TestDangerousTypesForcedToAttachment(t *testing.T) {
	e := newEnv(t)
	a := e.signup("alice", true)
	cases := map[string]bool{
		"text/html": true, "text/html; charset=utf-8": true, "image/svg+xml": true, "application/xml": true,
		"application/rss+xml": true, "": true, "application/octet-stream": true,
		"image/png": false, "video/mp4": false, "text/plain": false, "application/pdf": false,
	}
	i := 0
	for mt, want := range cases {
		i++
		f := e.addFileMime(a, a.personalRoot(), fmt.Sprintf("f%d", i), "x", mt)
		r := a.mustStatus(a.raw("GET", "/api/files/"+f.ID.String()+"/content", nil, nil), 200)
		got := strings.HasPrefix(r.Header.Get("Content-Disposition"), "attachment")
		if got != want {
			t.Errorf("%q: attachment=%v, want %v", mt, got, want)
		}
		if r.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%q: missing nosniff", mt)
		}
	}
}

func TestUploadEndToEnd(t *testing.T) {
	e := newEnv(t)
	a := e.signup("alice", true)
	data := bytes.Repeat([]byte("cubby!"), 300_000) // 1.8 MB -> 2 parts at 1 MiB

	var init struct {
		UploadID  string `json:"upload_id"`
		PartSize  int    `json:"part_size"`
		PartCount int    `json:"part_count"`
	}
	a.mustStatus(a.do("POST", "/api/uploads", map[string]any{
		"parent_id": a.personalRoot(), "name": "big.bin", "size": len(data), "on_conflict": "fail",
	}), 201).JSON(&init)
	if init.PartCount != 2 {
		t.Fatalf("parts = %d", init.PartCount)
	}
	// Send parts out of order.
	for _, n := range []int{1, 0} {
		lo, hi := n*init.PartSize, min((n+1)*init.PartSize, len(data))
		ps := sha256.Sum256(data[lo:hi])
		a.mustStatus(a.raw("PUT", fmt.Sprintf("/api/uploads/%s/parts/%d", init.UploadID, n), bytes.NewReader(data[lo:hi]),
			map[string]string{"X-Cubby-CSRF": "1", "Origin": origin, "X-Part-SHA256": hex.EncodeToString(ps[:])}), 204)
	}
	var n node
	a.mustStatus(a.do("POST", "/api/uploads/"+init.UploadID+"/complete", nil), 200).JSON(&n)
	if n.Name != "big.bin" || n.Size == nil || *n.Size != int64(len(data)) {
		t.Fatalf("node = %+v", n)
	}
	r := a.mustStatus(a.raw("GET", "/api/files/"+n.ID.String()+"/content", nil, nil), 200)
	if !bytes.Equal(r.Body, data) {
		t.Fatal("downloaded bytes differ")
	}

	// Uploading the same name with fail -> 409; replace -> same node, new blob.
	r = a.do("POST", "/api/uploads", map[string]any{"parent_id": a.personalRoot(), "name": "big.bin", "size": 3, "on_conflict": "fail"})
	if r.StatusCode != 409 || r.Code() != "name_conflict" {
		t.Fatalf("conflict: %d %s", r.StatusCode, r.Body)
	}
}
