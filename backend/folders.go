package main

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	errFolderConflict = errors.New("Папка с таким названием уже есть на этом уровне")
	errFolderLength   = errors.New("Путь к папке или её подпапке станет длиннее 512 символов")
)

// Rename a whole branch, including empty descendants. Feed writes also register
// paths via a trigger, so lock tables in the same order as those writes.
func renameFolder(ctx context.Context, db *pgxpool.Pool, path, name string) error {
	target := path[:strings.LastIndexByte(path, '/')+1] + name
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `LOCK TABLE feeds, feed_folders IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		return relocateBranch(ctx, tx, path, target)
	})
}

func relocateBranch(ctx context.Context, tx pgx.Tx, path, target string) error {
	var exists, conflict, tooLong bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM feed_folders WHERE path=$1),
   EXISTS(SELECT FROM feed_folders WHERE path=$2),
   EXISTS(SELECT FROM feed_folders WHERE (path=$1 OR starts_with(path,$1 || '/'))
     AND length(path)-length($1)+length($2)>512)`, path, target).Scan(&exists, &conflict, &tooLong)
	if err != nil {
		return err
	}
	if !exists {
		return pgx.ErrNoRows
	}
	if target == path {
		return nil
	}
	if conflict {
		return errFolderConflict
	}
	if tooLong {
		return errFolderLength
	}
	if _, err = tx.Exec(ctx, `UPDATE feed_folders SET path=$2 || substr(path,length($1)+1)
   WHERE path=$1 OR starts_with(path,$1 || '/')`, path, target); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE feeds SET folder=$2 || substr(folder,length($1)+1)
   WHERE folder=$1 OR starts_with(folder,$1 || '/')`, path, target)
	return err
}

func handleRenameFolder(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool, path, name string) {
	name = strings.TrimSpace(name)
	if name == "" || strings.Contains(name, "/") {
		http.Error(w, "Введите название без символа /", 400)
		return
	}
	if !validFolder(w, &name) {
		return
	}
	err := renameFolder(r.Context(), db, path, name)
	switch err {
	case nil:
		w.WriteHeader(http.StatusNoContent)
	case pgx.ErrNoRows:
		http.Error(w, "Папка больше не существует", 404)
	case errFolderConflict:
		http.Error(w, err.Error(), 409)
	case errFolderLength:
		http.Error(w, err.Error(), 400)
	default:
		reply(w, nil, err)
	}
}

var errFolderNotEmpty = errors.New("В папке есть фиды. Обновите список и подтвердите удаление.")

func deleteFolder(ctx context.Context, db *pgxpool.Pool, path string, confirmed bool) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "LOCK TABLE feeds, feed_folders IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE feeds SET folder='' WHERE folder=$1 OR starts_with(folder,$1 || '/')`, path)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 && !confirmed {
			return errFolderNotEmpty
		}
		tag, err = tx.Exec(ctx, `DELETE FROM feed_folders WHERE path=$1 OR starts_with(path,$1 || '/')`, path)
		if err == nil && tag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return err
	})
}
