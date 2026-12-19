package trivy

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	bolt "go.etcd.io/bbolt"
)

const (
	DatabaseFilename = "trivy.db"
	MetadataFilename = "metadata.json"
)

type Metadata struct {
	Version    int       `json:"Version"`
	NextUpdate time.Time `json:"NextUpdate"`
}

func ReadMetadata(dir string) (Metadata, error) {
	data, err := os.ReadFile(filepath.Join(dir, MetadataFilename))
	if err != nil {
		return Metadata{}, err
	}
	var metadata Metadata
	if err := json.Unmarshal(data, &metadata); err != nil {
		return Metadata{}, fmt.Errorf("decode metadata: %w", err)
	}
	if metadata.Version < 1 || metadata.NextUpdate.IsZero() {
		return Metadata{}, fmt.Errorf("metadata is missing version or NextUpdate")
	}
	return metadata, nil
}

func ValidateDirectory(dir string) error {
	if _, err := ReadMetadata(dir); err != nil {
		return err
	}
	return ValidateDatabase(filepath.Join(dir, DatabaseFilename))
}

func ValidateDatabase(path string) error {
	db, err := bolt.Open(path, 0o640, &bolt.Options{ReadOnly: true, Timeout: time.Second})
	if err != nil {
		return fmt.Errorf("open trivy database: %w", err)
	}
	defer func() { _ = db.Close() }()
	validRecords := 0
	err = db.View(func(tx *bolt.Tx) error {
		return tx.ForEach(func(_ []byte, bucket *bolt.Bucket) error {
			count, err := countRecords(bucket)
			validRecords += count
			return err
		})
	})
	if err != nil {
		return fmt.Errorf("read trivy database: %w", err)
	}
	if validRecords == 0 {
		return fmt.Errorf("trivy database has no records")
	}
	return nil
}

func countRecords(bucket *bolt.Bucket) (int, error) {
	count := 0
	err := bucket.ForEach(func(key, value []byte) error {
		if value != nil {
			if len(value) > 0 {
				count++
			}
			return nil
		}
		nested := bucket.Bucket(key)
		if nested == nil {
			return nil
		}
		nestedCount, err := countRecords(nested)
		if err != nil {
			return err
		}
		count += nestedCount
		return nil
	})
	return count, err
}
