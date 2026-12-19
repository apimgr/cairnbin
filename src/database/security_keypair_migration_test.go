package database

import (
	"database/sql"
	"testing"
	"time"
)

func TestMSSQLCreditNameMigrationRecognizesTargetWidth(t *testing.T) {
	for _, tc := range []struct {
		name      string
		dataType  string
		maxLength sql.NullInt64
		want      bool
	}{
		{name: "target nvarchar width", dataType: "nvarchar", maxLength: sql.NullInt64{Int64: 200, Valid: true}, want: true},
		{name: "legacy narrower width", dataType: "nvarchar", maxLength: sql.NullInt64{Int64: 100, Valid: true}},
		{name: "max width", dataType: "nvarchar", maxLength: sql.NullInt64{Int64: -1, Valid: true}},
		{name: "other type", dataType: "varchar", maxLength: sql.NullInt64{Int64: 200, Valid: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := mssqlCreditNameColumnIsTarget(tc.dataType, tc.maxLength); got != tc.want {
				t.Fatalf("target width = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSecurityKeypairSchemaMigratesLegacyRow(t *testing.T) {
	opened, err := NewDatabase("sqlite", t.TempDir()+"/security.db")
	if err != nil {
		t.Fatal(err)
	}
	s := opened.(*SQLiteDB)
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close database: %v", err)
		}
	})
	if _, err := s.db.Exec(`DROP TABLE security_pgp_key_metadata`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TABLE security_keypair (
		id INTEGER PRIMARY KEY, fingerprint TEXT NOT NULL, created_at DATETIME NOT NULL,
		expires_at DATETIME, last_rotated_at DATETIME, keyservers_published TEXT NOT NULL,
		revoked INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	created := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	if _, err := s.db.Exec(`INSERT INTO security_keypair VALUES (1, ?, ?, NULL, NULL, '', 1)`, "AABB", created); err != nil {
		t.Fatal(err)
	}
	if err := ensureSchemaDriver(s.db.DB, "sqlite"); err != nil {
		t.Fatalf("migrate legacy PGP metadata: %v", err)
	}
	got, err := s.GetSecurityKeypair()
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Fingerprint != "AABB" || !got.CreatedAt.Equal(created) || !got.Revoked {
		t.Fatalf("migrated metadata = %+v", got)
	}
	var published string
	if err := s.readDB.QueryRow(`SELECT keyservers_published FROM security_pgp_key_metadata WHERE id = 1`).Scan(&published); err != nil {
		t.Fatal(err)
	}
	if published != "[]" {
		t.Fatalf("legacy empty keyserver state = %q, want []", published)
	}
}
