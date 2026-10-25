package migrations_test

import (
	"context"
	"testing"

	"github.com/shamir0xe/0xespace-core/internal/testutil"
	"github.com/shamir0xe/0xespace-core/migrations"
)

// Simulates production: data written by the Python backend exists before 00003.
func TestPostSequenceAndPublicKeysFromLegacyData(t *testing.T) {
	db := testutil.DB(t)
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := migrations.Run(ctx, sqlDB, "down-to", "2"); err != nil {
		t.Fatal(err)
	}

	for _, q := range []string{
		`INSERT INTO users (id, username, password, email, is_admin, created_at, updated_at) VALUES ('U1', 'legacy.admin', '\x00', 'a@x.io', true, now(), now())`,
		`INSERT INTO posts (id, user_id, title, content, created_at, updated_at) VALUES ('9', 'U1', 't', 'c', now(), now()), ('41', 'U1', 't', 'c', now(), now()), ('01HXLEGACYULID', 'U1', 't', 'c', now(), now())`,
		`INSERT INTO generals (id, key, value, user_id, created_at, updated_at) VALUES ('G1', 'github', 'gh', 'U1', now(), now()), ('G2', 'email_template_verification_code', '<html>', 'U1', now(), now())`,
		`INSERT INTO ratings (id, value, user_id, ratingable_id, ratingable_type, created_at, updated_at) VALUES ('R1', 1, 'U1', '9', 'post', now() - interval '1 day', now() - interval '1 day'), ('R2', 5, 'U1', '9', 'post', now(), now())`,
	} {
		if err := db.Exec(q).Error; err != nil {
			t.Fatalf("seed: %v\n%s", err, q)
		}
	}

	if err := migrations.Run(ctx, sqlDB, "up"); err != nil {
		t.Fatal(err)
	}

	var nextID string
	if err := db.Raw(`INSERT INTO posts (user_id, title, content, created_at, updated_at) VALUES ('U1', 'new', 'c', now(), now()) RETURNING id`).Scan(&nextID).Error; err != nil {
		t.Fatal(err)
	}
	if nextID != "42" {
		t.Fatalf("next post id = %q, want 42 (after the highest numeric legacy id)", nextID)
	}

	var keys []struct {
		Key      string
		IsPublic bool
	}
	if err := db.Raw(`SELECT key, is_public FROM generals`).Scan(&keys).Error; err != nil {
		t.Fatal(err)
	}
	public := map[string]bool{}
	for _, k := range keys {
		public[k.Key] = k.IsPublic
	}
	if !public["github"] || public["email_template_verification_code"] || len(public) != 2 {
		t.Fatalf("visibility backfill: %v", public)
	}

	var kept []struct {
		ID    string
		Value int
	}
	if err := db.Raw(`SELECT id, value FROM ratings`).Scan(&kept).Error; err != nil {
		t.Fatal(err)
	}
	if len(kept) != 1 || kept[0].ID != "R2" {
		t.Fatalf("duplicate ratings must collapse to the most recent one: %v", kept)
	}
}

func TestPostSequenceStartsAtOneOnEmptyDB(t *testing.T) {
	db := testutil.DB(t)
	if err := db.Exec(`INSERT INTO users (id, username, password, email, is_admin, created_at, updated_at) VALUES ('U1', 'someone.x', '\x00', 'a@x.io', false, now(), now())`).Error; err != nil {
		t.Fatal(err)
	}
	var id string
	if err := db.Raw(`INSERT INTO posts (user_id, title, content, created_at, updated_at) VALUES ('U1', 't', 'c', now(), now()) RETURNING id`).Scan(&id).Error; err != nil {
		t.Fatal(err)
	}
	if id != "1" {
		t.Fatalf("first post id = %q, want 1", id)
	}
}
