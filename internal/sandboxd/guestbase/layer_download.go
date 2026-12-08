package guestbase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
)

// downloadLayer fetches one layer into a new file in dir and returns its path
// once the bytes match the manifest's digest. Nothing is extracted before
// that, so an attempt that failed has left nothing in the base. The caller
// removes the file.
//
// A failed pull leaves nothing a later run would accept: this file is removed,
// and the caller of Pull discards the tree it was composing, which enters the
// base cache only after a pull that succeeded. Refs: MGIT-145
func (c *client) downloadLayer(ctx context.Context, ref Ref, layer descriptor, dir string) (string, error) {
	file, err := os.CreateTemp(dir, ".layer-*.download")
	if err != nil {
		return "", fmt.Errorf("guest base: create a file for layer %s: %w", shortDigest(layer.Digest), err)
	}
	path := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("guest base: create a file for layer %s: %w", shortDigest(layer.Digest), err)
	}
	err = c.retrying(ctx, "layer "+shortDigest(layer.Digest), func() error {
		return c.downloadLayerOnce(ctx, ref, layer, path)
	})
	if err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// readFailure keeps the error a read gave, to tell a download that broke from
// a disk that would not take it.
type readFailure struct {
	r   io.Reader
	err error
}

func (f *readFailure) Read(p []byte) (int, error) {
	n, err := f.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		f.err = err
	}
	return n, err
}

// downloadLayerOnce makes one attempt, replacing whatever path holds.
func (c *client) downloadLayerOnce(ctx context.Context, ref Ref, layer descriptor, path string) (err error) {
	url := fmt.Sprintf("%s://%s/v2/%s/blobs/%s", c.scheme, ref.Registry, ref.Repository, layer.Digest)
	body, err := c.get(ctx, url, ref, nil)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0o600) //nolint:gosec // the file downloadLayer created
	if err != nil {
		return fmt.Errorf("guest base: write layer %s: %w", shortDigest(layer.Digest), err)
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("guest base: write layer %s: %w", shortDigest(layer.Digest), closeErr)
		}
	}()

	hasher := sha256.New()
	source := &readFailure{r: io.LimitReader(body, maxLayerBytes)}
	if _, err := io.Copy(io.MultiWriter(file, hasher), source); err != nil {
		if source.err != nil {
			return passing(fmt.Errorf("guest base: read layer %s: %w", shortDigest(layer.Digest), err))
		}
		return fmt.Errorf("guest base: write layer %s: %w", shortDigest(layer.Digest), err)
	}
	if got := "sha256:" + hex.EncodeToString(hasher.Sum(nil)); got != layer.Digest {
		return passing(fmt.Errorf(
			"guest base: layer digest mismatch: got %s, manifest says %s — the registry "+
				"served different bytes than were requested", got, layer.Digest))
	}
	return nil
}
