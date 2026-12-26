package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type folderTreeState struct {
	Paths    []string `json:"paths"`
	Revision string   `json:"revision"`
}

// Parents must precede their descendants so clients can build the tree in
// one pass. sort_index only matters relative to paths with the same parent.
func readFolderTree(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}) (folderTreeState, error) {
	rows, err := db.Query(ctx, `SELECT path FROM feed_folders
 ORDER BY length(path)-length(replace(path,'/','')), sort_index NULLS LAST, path`)
	if err != nil {
		return folderTreeState{}, err
	}
	paths, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return folderTreeState{}, err
	}
	// PostgreSQL text cannot contain NUL.
	revision := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(paths, "\x00"))))
	return folderTreeState{paths, revision}, nil
}

var (
	errFolderCycle  = errors.New("Нельзя переместить папку в себя или в её подпапку")
	errFolderStale  = errors.New("Дерево папок изменилось. Проверьте порядок и повторите перенос")
	errFolderAnchor = errors.New("Выберите соседнюю папку на нужном уровне")
)

func folderParent(path string) string {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[:i]
	}
	return ""
}

// before is an existing child of parent. Empty means append.
func planFolderMove(paths []string, path, parent, before string) (string, []string, error) {
	if !slices.Contains(paths, path) || (parent != "" && !slices.Contains(paths, parent)) {
		return "", nil, pgx.ErrNoRows
	}
	if parent == path || strings.HasPrefix(parent, path+"/") {
		return "", nil, errFolderCycle
	}
	target := path[strings.LastIndexByte(path, '/')+1:]
	if parent != "" {
		target = parent + "/" + target
	}
	if target != path && slices.Contains(paths, target) {
		return "", nil, errFolderConflict
	}
	var siblings []string
	for _, p := range paths {
		if p != path && folderParent(p) == parent {
			siblings = append(siblings, p)
		}
	}
	index := len(siblings)
	if before != "" {
		index = slices.Index(siblings, before)
		if index < 0 {
			return "", nil, errFolderAnchor
		}
	}
	return target, slices.Insert(siblings, index, target), nil
}

func handleMoveFolder(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	var body struct {
		Path     string  `json:"path"`
		Parent   *string `json:"parent"`
		Before   string  `json:"before"`
		Revision string  `json:"revision"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&body) != nil || strings.TrimSpace(body.Path) == "" || body.Parent == nil || body.Revision == "" {
		http.Error(w, "Укажите папку, родителя и версию дерева", 400)
		return
	}
	if !validFolder(w, &body.Path) || !validFolder(w, body.Parent) || !validFolder(w, &body.Before) {
		return
	}
	ctx := r.Context()
	var result folderTreeState
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `LOCK TABLE feeds, feed_folders IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		current, err := readFolderTree(ctx, tx)
		if err != nil {
			return err
		}
		if current.Revision != body.Revision {
			return errFolderStale
		}
		target, siblings, err := planFolderMove(current.Paths, body.Path, *body.Parent, body.Before)
		if err != nil {
			return err
		}
		if err = relocateBranch(ctx, tx, body.Path, target); err != nil {
			return err
		}
		// Gaps in the source branch are harmless. Only renumber the destination.
		_, err = tx.Exec(ctx, `UPDATE feed_folders f SET sort_index=s.pos
    FROM unnest($1::text[]) WITH ORDINALITY AS s(path,pos)
    WHERE f.path=s.path AND f.sort_index IS DISTINCT FROM s.pos`, siblings)
		if err != nil {
			return err
		}
		result, err = readFolderTree(ctx, tx)
		return err
	})
	switch err {
	case pgx.ErrNoRows:
		http.Error(w, "Папка больше не существует", 404)
	case errFolderConflict, errFolderStale:
		http.Error(w, err.Error(), 409)
	case errFolderLength, errFolderCycle, errFolderAnchor:
		http.Error(w, err.Error(), 400)
	default:
		reply(w, result, err)
	}
}
