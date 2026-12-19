package integration

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestAuthorizationHidesOtherUsersNodes(t *testing.T) {
	e := newEnv(t)
	a, b := e.signup("alice", true), e.signup("bob", false)

	secret := a.mkdir(a.personalRoot(), "secret")
	file, _ := e.addFile(a, secret.ID, "diary.txt", "dear diary")
	id := func(n uuid.UUID) string { return n.String() }

	// Bob probing Alice's nodes must see 404 everywhere, never 403.
	probes := []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/nodes/" + id(secret.ID), nil},
		{"GET", "/api/nodes/" + id(a.personalRoot()), nil},
		{"GET", "/api/nodes/" + id(secret.ID) + "/children", nil},
		{"GET", "/api/nodes/" + id(secret.ID) + "/summary", nil},
		{"PATCH", "/api/nodes/" + id(secret.ID), map[string]any{"name": "mine"}},
		{"DELETE", "/api/nodes/" + id(secret.ID), nil},
		{"POST", "/api/folders", map[string]any{"parent_id": secret.ID, "name": "x"}},
		{"GET", "/api/files/" + id(file.ID) + "/content", nil},
		{"GET", "/api/files/" + id(file.ID) + "/thumbnail", nil},
		{"POST", "/api/uploads", map[string]any{"parent_id": secret.ID, "name": "x", "size": 1, "on_conflict": "fail"}},
	}
	for _, p := range probes {
		r := b.do(p.method, p.path, p.body)
		if r.StatusCode != 404 {
			t.Errorf("%s %s: got %d %s, want 404", p.method, p.path, r.StatusCode, r.Body)
		}
	}
	// Bob can't move his own folder into Alice's space either.
	mine := b.mkdir(b.personalRoot(), "mine")
	if r := b.do("PATCH", "/api/nodes/"+id(mine.ID), map[string]any{"parent_id": secret.ID}); r.StatusCode != 404 {
		t.Errorf("move into foreign folder: %d", r.StatusCode)
	}
	// Nothing changed for Alice.
	if got := names(a.children(secret.ID)); got != "diary.txt" {
		t.Errorf("alice's folder changed: %q", got)
	}
}

func TestSharedSpaceBothCanModify(t *testing.T) {
	e := newEnv(t)
	a, b := e.signup("alice", true), e.signup("bob", false)
	if a.sharedRoot() != b.sharedRoot() {
		t.Fatal("users have different shared roots")
	}
	trip := a.mkdir(a.sharedRoot(), "trip")
	e.addFile(a, trip.ID, "map.txt", "x")

	if got := names(b.children(b.sharedRoot())); got != "trip" {
		t.Fatalf("bob sees %q", got)
	}
	var renamed node
	b.mustStatus(b.do("PATCH", "/api/nodes/"+trip.ID.String(), map[string]any{"name": "trip-2026"}), 200).JSON(&renamed)
	if renamed.Name != "trip-2026" {
		t.Fatal(renamed)
	}
	b.mustStatus(b.do("POST", "/api/folders", map[string]any{"parent_id": trip.ID, "name": "photos"}), 201)
	b.mustStatus(b.do("DELETE", "/api/nodes/"+trip.ID.String(), nil), 204)
	if got := names(a.children(a.sharedRoot())); got != "" {
		t.Fatalf("alice still sees %q", got)
	}
}

func TestFolderConflictPolicies(t *testing.T) {
	e := newEnv(t)
	a := e.signup("alice", true)
	root := a.personalRoot()
	docs := a.mkdir(root, "docs")

	// fail (default): 409 with the existing node.
	r := a.do("POST", "/api/folders", map[string]any{"parent_id": root, "name": "docs"})
	if r.StatusCode != 409 || r.Code() != "name_conflict" {
		t.Fatalf("fail policy: %d %s", r.StatusCode, r.Body)
	}
	var conflict struct{ Existing node }
	r.JSON(&conflict)
	if conflict.Existing.ID != docs.ID {
		t.Fatalf("existing = %+v", conflict.Existing)
	}

	// keep_both: "docs (1)", then "docs (2)".
	for _, want := range []string{"docs (1)", "docs (2)"} {
		var n node
		a.mustStatus(a.do("POST", "/api/folders", map[string]any{"parent_id": root, "name": "docs", "on_conflict": "keep_both"}), 201).JSON(&n)
		if n.Name != want {
			t.Fatalf("keep_both gave %q, want %q", n.Name, want)
		}
	}

	// replace on an existing folder returns it untouched (never deletes a tree).
	e.addFile(a, docs.ID, "keep.txt", "k")
	var same node
	a.mustStatus(a.do("POST", "/api/folders", map[string]any{"parent_id": root, "name": "docs", "on_conflict": "replace"}), 201).JSON(&same)
	if same.ID != docs.ID || names(a.children(docs.ID)) != "keep.txt" {
		t.Fatal("replace folder altered the existing folder")
	}

	// Rename conflict, and keep_both on rename.
	other := a.mkdir(root, "other")
	if r := a.do("PATCH", "/api/nodes/"+other.ID.String(), map[string]any{"name": "docs"}); r.StatusCode != 409 {
		t.Fatalf("rename conflict: %d", r.StatusCode)
	}
	var kb node
	a.mustStatus(a.do("PATCH", "/api/nodes/"+other.ID.String(), map[string]any{"name": "docs", "on_conflict": "keep_both"}), 200).JSON(&kb)
	if kb.Name != "docs (3)" {
		t.Fatalf("rename keep_both: %q", kb.Name)
	}

	// Invalid names / policies.
	for _, name := range []string{"", "a/b", "..", "   "} {
		if r := a.do("POST", "/api/folders", map[string]any{"parent_id": root, "name": name}); r.StatusCode != 400 {
			t.Errorf("name %q: %d", name, r.StatusCode)
		}
	}
	if r := a.do("POST", "/api/folders", map[string]any{"parent_id": root, "name": "z", "on_conflict": "bogus"}); r.StatusCode != 400 {
		t.Errorf("bogus policy: %d", r.StatusCode)
	}
}

func TestFileConflictsOnMove(t *testing.T) {
	e := newEnv(t)
	a := e.signup("alice", true)
	root := a.personalRoot()
	src := a.mkdir(root, "src")
	dst := a.mkdir(root, "dst")
	f1, key1 := e.addFile(a, src.ID, "photo.jpg", "new")
	_, key2 := e.addFile(a, dst.ID, "photo.jpg", "old")

	move := func(policy string) resp {
		return a.do("PATCH", "/api/nodes/"+f1.ID.String(), map[string]any{"parent_id": dst.ID, "on_conflict": policy})
	}
	if r := move("fail"); r.StatusCode != 409 {
		t.Fatalf("fail: %d", r.StatusCode)
	}
	var n node
	move("keep_both").JSON(&n)
	if n.Name != "photo (1).jpg" {
		t.Fatalf("keep_both name %q", n.Name)
	}
	// Move another file over photo.jpg with replace: old blob must disappear.
	f3, key3 := e.addFile(a, src.ID, "photo.jpg", "newer")
	a.mustStatus(a.do("PATCH", "/api/nodes/"+f3.ID.String(), map[string]any{"parent_id": dst.ID, "on_conflict": "replace"}), 200)
	if e.blobExists(key2) {
		t.Error("replaced file's blob was not deleted")
	}
	if !e.blobExists(key1) || !e.blobExists(key3) {
		t.Error("surviving blobs were deleted")
	}
	if got := names(a.children(dst.ID)); got != "photo (1).jpg,photo.jpg" {
		t.Fatalf("dst = %q", got)
	}
	// A folder can't replace a file.
	clash := a.mkdir(src.ID, "photo.jpg")
	if r := a.do("PATCH", "/api/nodes/"+clash.ID.String(), map[string]any{"parent_id": dst.ID, "on_conflict": "replace"}); r.StatusCode != 409 {
		t.Fatalf("folder over file: %d", r.StatusCode)
	}
}

func TestMoveIntoDescendantRejected(t *testing.T) {
	e := newEnv(t)
	a := e.signup("alice", true)
	top := a.mkdir(a.personalRoot(), "top")
	mid := a.mkdir(top.ID, "mid")
	leaf := a.mkdir(mid.ID, "leaf")

	for _, target := range []node{mid, leaf, top} { // descendants and itself
		r := a.do("PATCH", "/api/nodes/"+top.ID.String(), map[string]any{"parent_id": target.ID})
		if r.StatusCode != 400 || r.Code() != "invalid_move" {
			t.Errorf("move top into %s: %d %s", target.Name, r.StatusCode, r.Body)
		}
	}
	// A legal move still works: leaf up to root.
	a.mustStatus(a.do("PATCH", "/api/nodes/"+leaf.ID.String(), map[string]any{"parent_id": a.personalRoot()}), 200)
	// Roots can't be moved or deleted.
	if r := a.do("PATCH", "/api/nodes/"+a.personalRoot().String(), map[string]any{"parent_id": top.ID}); r.StatusCode != 400 {
		t.Errorf("move root: %d", r.StatusCode)
	}
	if r := a.do("DELETE", "/api/nodes/"+a.personalRoot().String(), nil); r.StatusCode != 400 || r.Code() != "cannot_delete_root" {
		t.Errorf("delete root: %d %s", r.StatusCode, r.Body)
	}
}

func TestMoveAcrossSpacesUpdatesSubtree(t *testing.T) {
	e := newEnv(t)
	a, b := e.signup("alice", true), e.signup("bob", false)
	proj := a.mkdir(a.personalRoot(), "proj")
	sub := a.mkdir(proj.ID, "sub")
	f, _ := e.addFile(a, sub.ID, "a.txt", "hi")

	var moved node
	a.mustStatus(a.do("PATCH", "/api/nodes/"+proj.ID.String(), map[string]any{"parent_id": a.sharedRoot()}), 200).JSON(&moved)
	if moved.SpaceID != a.spaces[1].ID {
		t.Fatalf("moved space = %s", moved.SpaceID)
	}
	// Every descendant is now in Shared, and Bob can read them.
	for _, id := range []uuid.UUID{sub.ID, f.ID} {
		var got struct{ Node node }
		b.mustStatus(b.do("GET", "/api/nodes/"+id.String(), nil), 200).JSON(&got)
		if got.Node.SpaceID != moved.SpaceID {
			t.Errorf("node %s still in space %s", id, got.Node.SpaceID)
		}
	}
	// Breadcrumb: Shared > proj > sub > a.txt
	var p struct{ Path []struct{ Name string } }
	b.mustStatus(b.do("GET", "/api/nodes/"+f.ID.String(), nil), 200).JSON(&p)
	var parts []string
	for _, it := range p.Path {
		parts = append(parts, it.Name)
	}
	if strings.Join(parts, "/") != "Shared/proj/sub/a.txt" {
		t.Errorf("path = %v", parts)
	}
	// And moving it back to Alice's private space hides it from Bob again.
	a.mustStatus(a.do("PATCH", "/api/nodes/"+proj.ID.String(), map[string]any{"parent_id": a.personalRoot()}), 200)
	if r := b.do("GET", "/api/nodes/"+f.ID.String(), nil); r.StatusCode != 404 {
		t.Errorf("bob after move back: %d", r.StatusCode)
	}
}

func TestRecursiveDeleteRemovesRowsAndBlobs(t *testing.T) {
	e := newEnv(t)
	a := e.signup("alice", true)
	top := a.mkdir(a.personalRoot(), "top")
	sub := a.mkdir(top.ID, "sub")
	_, k1 := e.addFile(a, top.ID, "one.txt", "1234")
	f2, k2 := e.addFile(a, sub.ID, "two.txt", "123456")
	_, keep := e.addFile(a, a.personalRoot(), "keep.txt", "keep")

	var sum struct{ Items, Bytes int64 }
	a.mustStatus(a.do("GET", "/api/nodes/"+top.ID.String()+"/summary", nil), 200).JSON(&sum)
	if sum.Items != 3 || sum.Bytes != 10 {
		t.Fatalf("summary = %+v", sum)
	}

	a.mustStatus(a.do("DELETE", "/api/nodes/"+top.ID.String(), nil), 204)

	for _, id := range []uuid.UUID{top.ID, sub.ID, f2.ID} {
		if r := a.do("GET", "/api/nodes/"+id.String(), nil); r.StatusCode != 404 {
			t.Errorf("node %s still exists: %d", id, r.StatusCode)
		}
	}
	if e.blobExists(k1) || e.blobExists(k2) {
		t.Error("blobs were not deleted")
	}
	if !e.blobExists(keep) {
		t.Error("unrelated blob was deleted")
	}
	if got := names(a.children(a.personalRoot())); got != "keep.txt" {
		t.Errorf("root = %q", got)
	}
}

func TestListingOrderFoldersFirst(t *testing.T) {
	e := newEnv(t)
	a := e.signup("alice", true)
	r := a.personalRoot()
	e.addFile(a, r, "apple.txt", "x")
	a.mkdir(r, "Zebra")
	a.mkdir(r, "banana")
	e.addFile(a, r, "Cherry.txt", "x")
	if got := names(a.children(r)); got != "banana,Zebra,apple.txt,Cherry.txt" {
		t.Fatalf("order = %q", got)
	}
}
