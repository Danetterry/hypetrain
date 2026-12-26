package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPlanFolderMove(t *testing.T) {
	paths := []string{"B", "A", "C", "A/x", "A/y", "A/x/z", "B/x"}
	for _, tc := range []struct {
		path, parent, before, target string
		want                         []string
		err                          error
	}{
		{"C", "", "B", "C", []string{"C", "B", "A"}, nil},
		{"B", "", "", "B", []string{"A", "C", "B"}, nil},
		{"A/y", "B", "B/x", "B/y", []string{"B/y", "B/x"}, nil},
		{"A/x/z", "A", "A/y", "A/z", []string{"A/x", "A/z", "A/y"}, nil},
		{"A/x", "", "", "x", []string{"B", "A", "C", "x"}, nil},
		{"A", "A/x/z", "", "", nil, errFolderCycle},
		{"A", "A", "", "", nil, errFolderCycle},
		{"A/x", "B", "", "", nil, errFolderConflict},
		{"A", "C", "A/x", "", nil, errFolderAnchor},
		{"B", "", "B", "", nil, errFolderAnchor},
		{"missing", "", "", "", nil, pgx.ErrNoRows},
		{"B", "missing", "", "", nil, pgx.ErrNoRows},
	} {
		target, order, err := planFolderMove(paths, tc.path, tc.parent, tc.before)
		if err != tc.err || target != tc.target || !slices.Equal(order, tc.want) {
			t.Errorf("%+v got %q %v %v", tc, target, order, err)
		}
	}
}

func TestMoveFolderInvalidBody(t *testing.T) {
	for _, body := range []string{`{}`, `{"path":"A","revision":"r"}`, `{"path":"A","parent":""}`, `{"path":"A","parent":"B//C","revision":"r"}`, `{"path":"A","parent":"","before":"/","revision":"r"}`} {
		w := httptest.NewRecorder()
		handleMoveFolder(w, httptest.NewRequest("PUT", "/api/folders", strings.NewReader(body)), nil)
		if w.Code != 400 {
			t.Fatal(body, w.Code)
		}
	}
}

// Runs on plain PostgreSQL, without the vector extension or production data.
func TestFolderMoveAPI(t *testing.T) {
	url := os.Getenv("HYPETRAIN_FOLDER_TEST_DB")
	if url == "" {
		t.Skip("set HYPETRAIN_FOLDER_TEST_DB for isolated folder API tests")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	name := fmt.Sprintf("folder_test_%d", time.Now().UnixNano())
	exec("CREATE SCHEMA " + name)
	defer db.Exec(ctx, "DROP SCHEMA "+name+" CASCADE")
	exec("SET search_path TO " + name)
	exec(`CREATE TABLE feeds(id int PRIMARY KEY,folder text NOT NULL);
  CREATE TABLE articles(id int PRIMARY KEY,feed_id int REFERENCES feeds(id));
  CREATE TABLE feed_folders(path text PRIMARY KEY);
  INSERT INTO feed_folders VALUES ('A'),('A/X'),('A/X/Empty'),('B'),('B/Y'),('C');
  INSERT INTO feeds VALUES(7,'A/X'),(8,'A');
  INSERT INTO articles VALUES(19,7);`)
	exec(folderSchema)
	exec(folderSchema)
	t.Setenv("MEDIA_CACHE_DIR", t.TempDir())
	mux := routes(db, nil, &Pipeline{db: db})
	call := func(method string, body any, status int) folderTreeState {
		t.Helper()
		data, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, "/api/folders?tree=1", bytes.NewReader(data)))
		if w.Code != status {
			t.Fatalf("%s %s got %d %s", method, data, w.Code, w.Body)
		}
		var tree folderTreeState
		if status == 200 && json.Unmarshal(w.Body.Bytes(), &tree) != nil {
			t.Fatal(w.Body)
		}
		return tree
	}
	get := func() folderTreeState { return call("GET", nil, 200) }
	move := func(path, parent, before, rev string, status int) folderTreeState {
		t.Helper()
		return call("PUT", map[string]string{"path": path, "parent": parent, "before": before, "revision": rev}, status)
	}
	first := get()
	root := move("C", "", "A", first.Revision, 200)
	if !slices.Equal(root.Paths[:3], []string{"C", "A", "B"}) || get().Revision != root.Revision {
		t.Fatal(root)
	}
	move("B", "", "C", first.Revision, 409)
	move("A", "A/X", "", root.Revision, 400)
	move("B", "", "A/X", root.Revision, 400)
	move("A", "Z", "", root.Revision, 404)
	if get().Revision != root.Revision {
		t.Fatal("rejected operation changed state")
	}
	nested := move("A", "B", "B/Y", root.Revision, 200)
	if !slices.Equal(get().Paths, []string{"C", "B", "B/A", "B/Y", "B/A/X", "B/A/X/Empty"}) {
		t.Fatal(nested)
	}
	checkFeed := func(want string) {
		t.Helper()
		var path string
		if err := db.QueryRow(ctx, `SELECT folder FROM feeds JOIN articles ON feed_id=feeds.id WHERE articles.id=19 AND feeds.id=7`).Scan(&path); err != nil || path != want {
			t.Fatal(path, err)
		}
	}
	checkFeed("B/A/X")
	top := move("B/A", "", "", nested.Revision, 200)
	checkFeed("A/X")
	if !slices.Equal(top.Paths[:3], []string{"C", "B", "A"}) {
		t.Fatal(top)
	}
	call("POST", map[string]string{"path": "B/X"}, 204)
	move("A/X", "B", "", get().Revision, 409)
	long := strings.Repeat(strings.Repeat("a", 80)+"/", 6) + strings.Repeat("x", 20)
	call("POST", map[string]string{"path": long}, 204)
	move("A", long, "", get().Revision, 400)
	checkFeed("A/X")
	call("PATCH", map[string]string{"path": "A", "name": "AA"}, 204)
	checkFeed("AA/X")
	if !slices.Equal(get().Paths[:3], []string{"C", "B", "AA"}) {
		t.Fatal(get())
	}
}
