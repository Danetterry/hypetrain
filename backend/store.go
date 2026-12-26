package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"io"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// Store keeps the raw JSON Feed item of every article in MinIO.
type Store struct {
	c      *minio.Client
	bucket string
}

func newStore(ctx context.Context, endpoint, user, pass, bucket string) (*Store, error) {
	c, err := minio.New(endpoint, &minio.Options{Creds: credentials.NewStaticV4(user, pass, "")})
	if err != nil {
		return nil, err
	}
	ok, err := c.BucketExists(ctx, bucket)
	if err != nil {
		return nil, err
	}
	if !ok {
		if err := c.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
			return nil, err
		}
	}
	return &Store{c, bucket}, nil
}

func objectKey(guid string) string {
	h := sha1.Sum([]byte(guid))
	return hex.EncodeToString(h[:]) + ".json"
}

func (s *Store) Put(ctx context.Context, guid string, raw []byte) error {
	_, err := s.c.PutObject(ctx, s.bucket, objectKey(guid), bytes.NewReader(raw), int64(len(raw)),
		minio.PutObjectOptions{ContentType: "application/json"})
	return err
}

func (s *Store) Get(ctx context.Context, guid string) ([]byte, error) {
	o, err := s.c.GetObject(ctx, s.bucket, objectKey(guid), minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	defer o.Close()
	return io.ReadAll(o)
}
