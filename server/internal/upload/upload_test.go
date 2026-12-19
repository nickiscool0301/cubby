package upload

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"cubby/internal/blob"
)

// ---- fake repo ----

type fakeRepo struct {
	mu       sync.Mutex
	folders  map[uuid.UUID]uuid.UUID // folder -> owner allowed
	uploads  map[uuid.UUID]Upload
	parts    map[uuid.UUID]map[int]Part
	children map[string]*fileRec // parentID/name
	failFin  error
}

type fileRec struct {
	node Node
	blob string
	sha  []byte
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		folders: map[uuid.UUID]uuid.UUID{}, uploads: map[uuid.UUID]Upload{},
		parts: map[uuid.UUID]map[int]Part{}, children: map[string]*fileRec{},
	}
}

func ck(p uuid.UUID, name string) string { return p.String() + "/" + name }

func (f *fakeRepo) CheckWritableFolder(_ context.Context, user, folder uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if owner, ok := f.folders[folder]; !ok || owner != user {
		return ErrNotFound
	}
	return nil
}
func (f *fakeRepo) FindChild(_ context.Context, p uuid.UUID, name string) (*Node, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r := f.children[ck(p, name)]; r != nil {
		n := r.node
		return &n, nil
	}
	return nil, nil
}
func (f *fakeRepo) CreateUpload(_ context.Context, u Upload) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploads[u.ID] = u
	f.parts[u.ID] = map[int]Part{}
	return nil
}
func (f *fakeRepo) GetUpload(_ context.Context, id, user uuid.UUID) (Upload, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.uploads[id]
	if !ok || u.UserID != user {
		return Upload{}, ErrNotFound
	}
	return u, nil
}
func (f *fakeRepo) SetStatus(_ context.Context, id uuid.UUID, s Status) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	u := f.uploads[id]
	u.Status, u.UpdatedAt = s, time.Now()
	f.uploads[id] = u
	return nil
}
func (f *fakeRepo) RecordPart(_ context.Context, id uuid.UUID, p Part) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.parts[id][p.Number] = p
	return nil
}
func (f *fakeRepo) ListParts(_ context.Context, id uuid.UUID) ([]Part, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Part
	for _, p := range f.parts[id] { // map order: deliberately unsorted
		out = append(out, p)
	}
	return out, nil
}
func (f *fakeRepo) DeleteUpload(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.uploads, id)
	delete(f.parts, id)
	return nil
}
func (f *fakeRepo) ListAbandoned(_ context.Context, before time.Time) ([]Upload, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Upload
	for _, u := range f.uploads {
		if (u.Status == StatusOpen || u.Status == StatusCompleting) && u.UpdatedAt.Before(before) {
			out = append(out, u)
		}
	}
	return out, nil
}
func (f *fakeRepo) Finalize(_ context.Context, p FinalizeParams) (Node, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failFin != nil {
		return Node{}, "", f.failFin
	}
	u := p.Upload
	name, replaced := u.Name, ""
	if old := f.children[ck(u.ParentID, name)]; old != nil {
		switch u.OnConflict {
		case ConflictFail:
			return Node{}, "", ErrNameConflict
		case ConflictKeepBoth:
			for i := 1; ; i++ {
				name = fmt.Sprintf("%s (%d)", u.Name, i)
				if f.children[ck(u.ParentID, name)] == nil {
					break
				}
			}
		case ConflictReplace:
			replaced = old.blob
		}
	}
	size, mt := u.Size, p.MimeType
	pid := u.ParentID
	n := Node{ID: uuid.Must(uuid.NewV7()), ParentID: &pid, Kind: "file", Name: name, Size: &size, MimeType: &mt, CreatedBy: u.UserID}
	f.children[ck(u.ParentID, name)] = &fileRec{node: n, blob: p.BlobKey, sha: p.SHA256}
	delete(f.uploads, u.ID) // stands in for "mark done"
	delete(f.parts, u.ID)
	return n, replaced, nil
}

// ---- harness ----

// limitedStore overrides FreeBytes to simulate a nearly full disk.
type limitedStore struct {
	blob.Store
	free uint64
}

func (l limitedStore) FreeBytes() (uint64, error) { return l.free, nil }

type env struct {
	t      *testing.T
	repo   *fakeRepo
	disk   *blob.Disk
	svc    *Service
	srv    *httptest.Server
	user   uuid.UUID
	folder uuid.UUID
	root   string
}

const testPartSize = 1024

func newEnv(t *testing.T, store func(*blob.Disk) blob.Store) *env {
	t.Helper()
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, ".cubby-volume"), nil, 0o644)
	disk, err := blob.NewDisk(root)
	if err != nil {
		t.Fatal(err)
	}
	var st blob.Store = disk
	if store != nil {
		st = store(disk)
	}
	e := &env{t: t, repo: newFakeRepo(), disk: disk, user: uuid.New(), folder: uuid.New(), root: root}
	e.repo.folders[e.folder] = e.user
	e.svc = NewService(e.repo, st, Config{PartSize: testPartSize, MaxFileSize: 1 << 20, AbandonAfter: 24 * time.Hour}, zap.NewNop())
	mux := http.NewServeMux()
	NewHandler(e.svc, func(r *http.Request) (uuid.UUID, bool) {
		id, err := uuid.Parse(r.Header.Get("X-Test-User"))
		return id, err == nil
	}, zap.NewNop()).Register(mux)
	e.srv = httptest.NewServer(mux)
	t.Cleanup(e.srv.Close)
	return e
}

func (e *env) do(method, path string, body io.Reader, hdr map[string]string) (int, []byte) {
	return e.doAs(e.user, method, path, body, hdr)
}

func (e *env) doAs(user uuid.UUID, method, path string, body io.Reader, hdr map[string]string) (int, []byte) {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, body)
	req.Header.Set("X-Test-User", user.String())
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

type initResp struct {
	UploadID  string `json:"upload_id"`
	PartSize  int    `json:"part_size"`
	PartCount int    `json:"part_count"`
}

func (e *env) init(name string, size int, policy string) (int, []byte) {
	body, _ := json.Marshal(map[string]any{"parent_id": e.folder, "name": name, "size": size, "on_conflict": policy})
	return e.do("POST", "/api/uploads", bytes.NewReader(body), nil)
}

func (e *env) mustInit(name string, size int, policy string) initResp {
	e.t.Helper()
	code, b := e.init(name, size, policy)
	if code != 201 {
		e.t.Fatalf("init: %d %s", code, b)
	}
	var r initResp
	json.Unmarshal(b, &r)
	return r
}

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func (e *env) putPart(id string, n int, data []byte) (int, []byte) {
	return e.do("PUT", fmt.Sprintf("/api/uploads/%s/parts/%d", id, n), bytes.NewReader(data), map[string]string{"X-Part-SHA256": sum(data)})
}

func (e *env) complete(id string) (int, []byte) {
	return e.do("POST", "/api/uploads/"+id+"/complete", nil, nil)
}

func partData(content []byte, n int) []byte {
	lo := n * testPartSize
	return content[lo:min(lo+testPartSize, len(content))]
}

func testContent(size int) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(i * 7)
	}
	return b
}

func errCode(b []byte) string {
	var e struct{ Code string }
	json.Unmarshal(b, &e)
	return e.Code
}

// uploadFile runs a whole small upload and returns the complete response.
func (e *env) uploadFile(name string, content []byte, policy string) (int, []byte) {
	e.t.Helper()
	code, b := e.init(name, len(content), policy)
	if code != 201 {
		return code, b
	}
	var r initResp
	json.Unmarshal(b, &r)
	for n := 0; n < r.PartCount; n++ {
		if c, b := e.putPart(r.UploadID, n, partData(content, n)); c != 204 {
			e.t.Fatalf("part: %d %s", c, b)
		}
	}
	return e.complete(r.UploadID)
}

func countBlobs(t *testing.T, root string) int {
	t.Helper()
	n := 0
	filepath.WalkDir(filepath.Join(root, "blobs"), func(_ string, d os.DirEntry, _ error) error {
		if d != nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

// ---- tests ----

func TestParallelOutOfOrderUploadAndComplete(t *testing.T) {
	e := newEnv(t, nil)
	content := testContent(testPartSize*10 + 100) // 11 parts, last short
	r := e.mustInit("big.bin", len(content), "fail")
	if r.PartCount != 11 || r.PartSize != testPartSize {
		t.Fatalf("%+v", r)
	}
	// Temp file is preallocated at full size.
	if st, err := os.Stat(filepath.Join(e.disk.TempDir(), r.UploadID)); err != nil || st.Size() != int64(len(content)) {
		t.Fatalf("temp file: %v %v", st, err)
	}

	var wg sync.WaitGroup
	for _, n := range []int{10, 3, 7, 0, 9, 1, 5, 2, 8, 4, 6} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code, b := e.putPart(r.UploadID, n, partData(content, n)); code != 204 {
				t.Errorf("part %d: %d %s", n, code, b)
			}
		}()
	}
	wg.Wait()

	code, b := e.complete(r.UploadID)
	if code != 200 {
		t.Fatalf("complete: %d %s", code, b)
	}
	var node Node
	json.Unmarshal(b, &node)
	rec := e.repo.children[ck(e.folder, "big.bin")]
	if rec == nil || node.ID != rec.node.ID {
		t.Fatal("node not created")
	}
	if rec.node.MimeType == nil || *rec.node.MimeType != "application/octet-stream" {
		t.Fatalf("mime %v", rec.node.MimeType)
	}
	if hex.EncodeToString(rec.sha) != sum(content) {
		t.Fatal("whole-file sha mismatch")
	}
	f, err := e.disk.Open(context.Background(), rec.blob)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(f)
	f.Close()
	if !bytes.Equal(got, content) {
		t.Fatal("blob content differs")
	}
	if entries, _ := os.ReadDir(e.disk.TempDir()); len(entries) != 0 {
		t.Fatalf("temp leftovers: %v", entries)
	}
}

func TestBadChecksum(t *testing.T) {
	e := newEnv(t, nil)
	content := testContent(testPartSize)
	r := e.mustInit("a.bin", len(content), "fail")
	code, b := e.do("PUT", "/api/uploads/"+r.UploadID+"/parts/0", bytes.NewReader(content),
		map[string]string{"X-Part-SHA256": sum([]byte("other"))})
	if code != 422 || errCode(b) != "checksum_mismatch" {
		t.Fatalf("%d %s", code, b)
	}
	_, b = e.do("GET", "/api/uploads/"+r.UploadID, nil, nil)
	if !strings.Contains(string(b), `"received_parts":[]`) {
		t.Fatalf("part must not be recorded: %s", b)
	}
	// Missing header.
	if code, _ = e.do("PUT", "/api/uploads/"+r.UploadID+"/parts/0", bytes.NewReader(content), nil); code != 400 {
		t.Fatalf("missing header: %d", code)
	}
}

func TestResumeViaStatus(t *testing.T) {
	e := newEnv(t, nil)
	content := testContent(testPartSize*3 - 5)
	r := e.mustInit("r.bin", len(content), "fail")
	e.putPart(r.UploadID, 2, partData(content, 2))
	e.putPart(r.UploadID, 0, partData(content, 0))

	code, b := e.do("GET", "/api/uploads/"+r.UploadID, nil, nil)
	var st struct {
		Name     string
		Count    int `json:"part_count"`
		Status   string
		Received []int `json:"received_parts"`
	}
	json.Unmarshal(b, &st)
	if code != 200 || st.Status != "open" || st.Name != "r.bin" || st.Count != 3 ||
		len(st.Received) != 2 || st.Received[0] != 0 || st.Received[1] != 2 {
		t.Fatalf("%d %s", code, b)
	}
	// Re-sending a part is idempotent; then send the missing one and finish.
	e.putPart(r.UploadID, 0, partData(content, 0))
	e.putPart(r.UploadID, 1, partData(content, 1))
	if code, b := e.complete(r.UploadID); code != 200 {
		t.Fatalf("%d %s", code, b)
	}
}

func TestCompleteWithMissingPart(t *testing.T) {
	e := newEnv(t, nil)
	content := testContent(testPartSize * 2)
	r := e.mustInit("m.bin", len(content), "fail")
	e.putPart(r.UploadID, 0, partData(content, 0))
	code, b := e.complete(r.UploadID)
	if code != 409 || errCode(b) != "missing_parts" {
		t.Fatalf("%d %s", code, b)
	}
	if e.repo.uploads[uuid.MustParse(r.UploadID)].Status != StatusOpen {
		t.Fatal("upload should return to open so the client can resume")
	}
	e.putPart(r.UploadID, 1, partData(content, 1))
	if code, b := e.complete(r.UploadID); code != 200 {
		t.Fatalf("%d %s", code, b)
	}
}

func TestWrongPartLengthAndRange(t *testing.T) {
	e := newEnv(t, nil)
	content := testContent(testPartSize + 10)
	big := testContent(testPartSize + 20)
	r := e.mustInit("l.bin", len(content), "fail")

	cases := []struct {
		name string
		n    int
		data []byte
	}{
		{"short non-last", 0, content[:testPartSize-1]},
		{"long non-last", 0, big[:testPartSize+1]},
		{"last too long", 1, big[testPartSize : testPartSize+11]},
		{"last too short", 1, content[testPartSize : testPartSize+9]},
		{"empty", 0, nil},
		{"n too big", 2, content[:10]},
		{"n negative", -1, content[:10]},
	}
	for _, c := range cases {
		if code, b := e.putPart(r.UploadID, c.n, c.data); code != 400 {
			t.Errorf("%s: %d %s", c.name, code, b)
		}
	}
	if code, b := e.putPart(r.UploadID, 1, content[testPartSize:]); code != 204 {
		t.Fatalf("valid short last part: %d %s", code, b)
	}
}

// A chunked body (unknown Content-Length) that overruns must still be caught by the byte counter.
func TestOverlongChunkedBodyRejected(t *testing.T) {
	e := newEnv(t, nil)
	content := testContent(testPartSize)
	r := e.mustInit("c.bin", len(content), "fail")
	extra := append(append([]byte{}, content...), 1, 2, 3)
	body := io.MultiReader(bytes.NewReader(extra)) // hides the length -> chunked encoding
	code, b := e.do("PUT", "/api/uploads/"+r.UploadID+"/parts/0", body, map[string]string{"X-Part-SHA256": sum(content)})
	if code != 400 || errCode(b) != "invalid_part_length" {
		t.Fatalf("%d %s", code, b)
	}
}

func TestAbort(t *testing.T) {
	e := newEnv(t, nil)
	r := e.mustInit("x.bin", 10, "fail")
	tmp := filepath.Join(e.disk.TempDir(), r.UploadID)
	if _, err := os.Stat(tmp); err != nil {
		t.Fatal(err)
	}
	if code, _ := e.do("DELETE", "/api/uploads/"+r.UploadID, nil, nil); code != 204 {
		t.Fatalf("abort %d", code)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatal("temp file should be removed")
	}
	if code, _ := e.do("GET", "/api/uploads/"+r.UploadID, nil, nil); code != 404 {
		t.Fatalf("upload row should be gone: %d", code)
	}
}

func TestOtherUserGets404(t *testing.T) {
	e := newEnv(t, nil)
	r := e.mustInit("p.bin", 10, "fail")
	other := uuid.New()
	for _, c := range []struct{ m, p string }{
		{"GET", "/api/uploads/" + r.UploadID},
		{"POST", "/api/uploads/" + r.UploadID + "/complete"},
		{"DELETE", "/api/uploads/" + r.UploadID},
		{"PUT", "/api/uploads/" + r.UploadID + "/parts/0"},
	} {
		code, b := e.doAs(other, c.m, c.p, bytes.NewReader(nil), map[string]string{"X-Part-SHA256": sum(nil)})
		if code != 404 || errCode(b) != "not_found" {
			t.Errorf("%s %s: %d %s", c.m, c.p, code, b)
		}
	}
	body, _ := json.Marshal(map[string]any{"parent_id": e.folder, "name": "n", "size": 1})
	if code, _ := e.doAs(other, "POST", "/api/uploads", bytes.NewReader(body), nil); code != 404 {
		t.Fatalf("init in foreign folder: %d", code)
	}
}

func TestUnauthenticated(t *testing.T) {
	e := newEnv(t, nil)
	resp, err := http.Get(e.srv.URL + "/api/uploads/" + uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 401 || errCode(b) != "unauthenticated" {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}

func TestAbandonedSweep(t *testing.T) {
	e := newEnv(t, nil)
	old := e.mustInit("old.bin", 10, "fail")
	fresh := e.mustInit("new.bin", 10, "fail")
	oid := uuid.MustParse(old.UploadID)
	u := e.repo.uploads[oid]
	u.UpdatedAt = time.Now().Add(-25 * time.Hour)
	e.repo.uploads[oid] = u

	e.svc.sweep(context.Background())

	if _, ok := e.repo.uploads[oid]; ok {
		t.Fatal("old upload should be gone")
	}
	if _, err := os.Stat(filepath.Join(e.disk.TempDir(), old.UploadID)); !os.IsNotExist(err) {
		t.Fatal("old temp should be gone")
	}
	if _, err := os.Stat(filepath.Join(e.disk.TempDir(), fresh.UploadID)); err != nil {
		t.Fatal("fresh upload must survive")
	}
}

func TestRunCleanupStopsOnCancel(t *testing.T) {
	e := newEnv(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { e.svc.RunCleanup(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunCleanup did not stop")
	}
}

func TestMarkerMissingIs503(t *testing.T) {
	e := newEnv(t, nil)
	os.Remove(filepath.Join(e.root, ".cubby-volume"))
	code, b := e.init("a", 1, "fail")
	if code != 503 || errCode(b) != "storage_unavailable" {
		t.Fatalf("%d %s", code, b)
	}
}

func TestFreeSpaceGuard(t *testing.T) {
	e := newEnv(t, func(d *blob.Disk) blob.Store { return limitedStore{d, 5000} })
	e.svc.cfg.MinFreeBytes = 1000
	if code, b := e.init("fits", 3999, "fail"); code != 201 {
		t.Fatalf("%d %s", code, b)
	}
	code, b := e.init("toobig", 4001, "fail")
	if code != 507 || errCode(b) != "insufficient_storage" {
		t.Fatalf("%d %s", code, b)
	}
	// Larger than all free space must not underflow the unsigned math.
	if code, _ := e.init("huge", 6000, "fail"); code != 507 {
		t.Fatalf("underflow case: %d", code)
	}
}

func TestInitValidation(t *testing.T) {
	e := newEnv(t, nil)
	cases := map[string]struct {
		name string
		size int
		want int
		code string
	}{
		"empty name": {"", 1, 400, "invalid_name"},
		"slash":      {"a/b", 1, 400, "invalid_name"},
		"nul":        {"a\x00b", 1, 400, "invalid_name"},
		"dotdot":     {"..", 1, 400, "invalid_name"},
		"too long":   {strings.Repeat("a", 256), 1, 400, "invalid_name"},
		"negative":   {"a", -1, 400, "invalid_size"},
		"too large":  {"a", 1<<20 + 1, 413, "file_too_large"},
		"max ok":     {strings.Repeat("a", 255), 1 << 20, 201, ""},
		"zero size":  {"empty", 0, 201, ""},
	}
	for name, c := range cases {
		code, b := e.init(c.name, c.size, "fail")
		if code != c.want || (c.code != "" && errCode(b) != c.code) {
			t.Errorf("%s: %d %s", name, code, b)
		}
	}
	if code, b := e.init("x", 1, "bogus"); code != 400 {
		t.Errorf("bad policy: %d %s", code, b)
	}
	if r := e.mustInit("exact", testPartSize*2, "fail"); r.PartCount != 2 {
		t.Errorf("exact multiple: %+v", r)
	}
	if r := e.mustInit("zero", 0, "fail"); r.PartCount != 1 {
		t.Errorf("zero size: %+v", r)
	}
}

func TestZeroByteUpload(t *testing.T) {
	e := newEnv(t, nil)
	r := e.mustInit("empty.txt", 0, "fail")
	if code, b := e.putPart(r.UploadID, 0, nil); code != 204 {
		t.Fatalf("%d %s", code, b)
	}
	if code, b := e.complete(r.UploadID); code != 200 {
		t.Fatalf("%d %s", code, b)
	}
}

func TestConflictFailAtInitReturnsExisting(t *testing.T) {
	e := newEnv(t, nil)
	if code, b := e.uploadFile("dup.txt", []byte("one"), "fail"); code != 200 {
		t.Fatalf("%d %s", code, b)
	}
	code, b := e.init("dup.txt", 3, "fail")
	var body struct {
		Code     string
		Existing Node
	}
	json.Unmarshal(b, &body)
	if code != 409 || body.Code != "name_conflict" || body.Existing.Name != "dup.txt" {
		t.Fatalf("%d %s", code, b)
	}
}

func TestConflictRaceAtCompleteRemovesBlob(t *testing.T) {
	e := newEnv(t, nil)
	r := e.mustInit("race.txt", 5, "fail")
	e.putPart(r.UploadID, 0, []byte("hello"))
	// Someone else takes the name between init and complete.
	if code, b := e.uploadFile("race.txt", []byte("winner"), "fail"); code != 200 {
		t.Fatalf("%d %s", code, b)
	}
	code, b := e.complete(r.UploadID)
	if code != 409 || errCode(b) != "name_conflict" {
		t.Fatalf("%d %s", code, b)
	}
	if n := countBlobs(t, e.root); n != 1 {
		t.Fatalf("losing blob must be removed; blobs on disk: %d", n)
	}
	if entries, _ := os.ReadDir(e.disk.TempDir()); len(entries) != 0 {
		t.Fatalf("temp leftovers: %v", entries)
	}
}

func TestKeepBoth(t *testing.T) {
	e := newEnv(t, nil)
	e.uploadFile("k.txt", []byte("one"), "fail")
	code, b := e.uploadFile("k.txt", []byte("two"), "keep_both")
	var n Node
	json.Unmarshal(b, &n)
	if code != 200 || n.Name == "k.txt" {
		t.Fatalf("%d %s", code, b)
	}
	if countBlobs(t, e.root) != 2 {
		t.Fatal("both blobs should exist")
	}
}

func TestReplaceDeletesOldBlobAndThumb(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	e.uploadFile("r.txt", []byte("old"), "fail")
	oldKey := e.repo.children[ck(e.folder, "r.txt")].blob
	thumbKey := blob.ThumbKey(oldKey)
	e.disk.Put(ctx, thumbKey, strings.NewReader("thumb"))

	if code, b := e.uploadFile("r.txt", []byte("new!"), "replace"); code != 200 {
		t.Fatalf("%d %s", code, b)
	}
	if _, err := e.disk.Stat(ctx, oldKey); err != blob.ErrNotFound {
		t.Fatalf("old blob should be deleted: %v", err)
	}
	if _, err := e.disk.Stat(ctx, thumbKey); err != blob.ErrNotFound {
		t.Fatalf("old thumb should be deleted: %v", err)
	}
	if countBlobs(t, e.root) != 1 {
		t.Fatal("only the new blob should remain")
	}
}

func TestFinalizeErrorCleansUp(t *testing.T) {
	e := newEnv(t, nil)
	e.repo.failFin = fmt.Errorf("db down")
	code, b := e.uploadFile("f.txt", []byte("x"), "fail")
	if code != 500 || errCode(b) != "internal" || strings.Contains(string(b), "db down") {
		t.Fatalf("%d %s", code, b)
	}
	if countBlobs(t, e.root) != 0 {
		t.Fatal("blob should be removed")
	}
}

func TestMimeSniffing(t *testing.T) {
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 20)...)
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"pic.dat", png, "image/png"},                            // content wins over extension
		{"style.css", []byte("body { color: red }"), "text/css"}, // extension fallback for text/plain
		{"data.bin", []byte{0, 1, 2, 3, 0xff}, "application/octet-stream"},
		{"notes", []byte("plain words"), "text/plain"},
		{"page.html", []byte("<html><body>x</body></html>"), "text/html"},
	}
	for _, c := range cases {
		if got := sniffMime(c.data, c.name); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestCompleteTwiceFails(t *testing.T) {
	e := newEnv(t, nil)
	r := e.mustInit("t.txt", 3, "fail")
	e.putPart(r.UploadID, 0, []byte("abc"))
	if code, _ := e.complete(r.UploadID); code != 200 {
		t.Fatal("first complete")
	}
	if code, _ := e.complete(r.UploadID); code == 200 {
		t.Fatal("second complete must not succeed")
	}
}
