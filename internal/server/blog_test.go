package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// signUp registers and verifies a user over HTTP and returns their token.
func signUp(t *testing.T, r *gin.Engine, m *captureMailer, db *gorm.DB, username string, admin bool) string {
	t.Helper()
	email := username + "@example.com"
	res := do(t, r, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"username": username, "email": email, "password": "s3cret-pass",
	}, "")
	if res.Code != http.StatusCreated {
		t.Fatalf("register %s: %d %v", username, res.Code, res.Body)
	}
	if admin {
		if err := db.Exec("UPDATE users SET is_admin = true WHERE username = ?", username).Error; err != nil {
			t.Fatal(err)
		}
	}
	res = do(t, r, http.MethodPost, "/api/v1/auth/verify-email", map[string]string{"login": username, "code": m.code(t)}, "")
	if res.Code != http.StatusOK {
		t.Fatalf("verify %s: %d %v", username, res.Code, res.Body)
	}
	return res.Body["token"].(string)
}

func expect(t *testing.T, res response, status int, what string) response {
	t.Helper()
	if res.Code != status {
		t.Fatalf("%s: got %d %v, want %d", what, res.Code, res.Body, status)
	}
	return res
}

func count(t *testing.T, db *gorm.DB, table, where string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := db.Table(table).Where(where, args...).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPostsCRUDAndPermissions(t *testing.T) {
	r, m, db := newTestEnv(t, 1000, 100)
	admin := signUp(t, r, m, db, "admin.user", true)
	reader := signUp(t, r, m, db, "reader.user", false)
	body := map[string]string{"title": "Hello", "content": "World"}

	expect(t, do(t, r, http.MethodPost, "/api/v1/posts", body, ""), 401, "anonymous create")
	expect(t, do(t, r, http.MethodPost, "/api/v1/posts", body, reader), 403, "non-admin create")
	expect(t, do(t, r, http.MethodPost, "/api/v1/posts", map[string]string{"title": " ", "content": "x"}, admin), 400, "blank title")

	first := expect(t, do(t, r, http.MethodPost, "/api/v1/posts", body, admin), 201, "create")
	if first.Body["id"] != "1" || first.Body["author"].(map[string]any)["username"] != "admin.user" {
		t.Fatalf("unexpected post: %v", first.Body)
	}
	long := strings.Repeat("é", 500)
	second := expect(t, do(t, r, http.MethodPost, "/api/v1/posts", map[string]string{"title": "Second", "content": long}, admin), 201, "create 2")
	if second.Body["id"] != "2" {
		t.Fatalf("ids must come from the sequence: %v", second.Body["id"])
	}
	expect(t, do(t, r, http.MethodPost, "/api/v1/posts", map[string]string{"title": "Third", "content": "3"}, admin), 201, "create 3")

	list := expect(t, do(t, r, http.MethodGet, "/api/v1/posts?page_size=2", nil, ""), 200, "list")
	items := list.Body["items"].([]any)
	if len(items) != 2 || list.Body["total"] != float64(3) {
		t.Fatalf("pagination: %v", list.Body)
	}
	if items[0].(map[string]any)["title"] != "Third" {
		t.Fatalf("newest first: %v", items)
	}
	s := items[1].(map[string]any)
	if _, hasContent := s["content"]; hasContent || utf8.RuneCountInString(s["excerpt"].(string)) != 200 {
		t.Fatalf("list items carry a 200-character excerpt, not content: %v", s)
	}
	expect(t, do(t, r, http.MethodGet, "/api/v1/posts?page_size=1000", nil, ""), 400, "page_size too large")

	got := expect(t, do(t, r, http.MethodGet, "/api/v1/posts/2", nil, ""), 200, "get")
	if got.Body["content"] != long || got.Body["rating_avg"] != nil || got.Body["rating_count"] != float64(0) {
		t.Fatalf("unexpected post: %v", got.Body)
	}
	expect(t, do(t, r, http.MethodGet, "/api/v1/posts/999", nil, ""), 404, "missing post")

	upd := expect(t, do(t, r, http.MethodPatch, "/api/v1/posts/1", map[string]string{"title": "Hello again"}, admin), 200, "update")
	if upd.Body["title"] != "Hello again" || upd.Body["content"] != "World" {
		t.Fatalf("partial update: %v", upd.Body)
	}
	expect(t, do(t, r, http.MethodPatch, "/api/v1/posts/1", map[string]string{}, admin), 400, "empty update")
	expect(t, do(t, r, http.MethodPatch, "/api/v1/posts/999", map[string]string{"title": "x"}, admin), 404, "update missing")
	expect(t, do(t, r, http.MethodDelete, "/api/v1/posts/1", nil, reader), 403, "non-admin delete")
}

func TestRatingsAndComments(t *testing.T) {
	r, m, db := newTestEnv(t, 1000, 100)
	admin := signUp(t, r, m, db, "admin.user", true)
	alice := signUp(t, r, m, db, "alice.user", false)
	bob := signUp(t, r, m, db, "bob.user1", false)
	expect(t, do(t, r, http.MethodPost, "/api/v1/posts", map[string]string{"title": "T", "content": "C"}, admin), 201, "create post")

	// Ratings: one per user, re-rating replaces.
	expect(t, do(t, r, http.MethodPut, "/api/v1/posts/1/rating", map[string]int{"value": 4}, ""), 401, "anonymous rating")
	expect(t, do(t, r, http.MethodPut, "/api/v1/posts/1/rating", map[string]int{"value": 6}, alice), 400, "out of range")
	expect(t, do(t, r, http.MethodPut, "/api/v1/posts/999/rating", map[string]int{"value": 4}, alice), 404, "missing post")
	expect(t, do(t, r, http.MethodPut, "/api/v1/posts/1/rating", map[string]int{"value": 4}, alice), 200, "alice rates")
	res := expect(t, do(t, r, http.MethodPut, "/api/v1/posts/1/rating", map[string]int{"value": 5}, bob), 200, "bob rates")
	if res.Body["rating_avg"] != 4.5 || res.Body["rating_count"] != float64(2) || res.Body["my_rating"] != float64(5) {
		t.Fatalf("stats after two ratings: %v", res.Body)
	}
	res = expect(t, do(t, r, http.MethodPut, "/api/v1/posts/1/rating", map[string]int{"value": 2}, alice), 200, "alice re-rates")
	if res.Body["rating_avg"] != 3.5 || res.Body["rating_count"] != float64(2) {
		t.Fatalf("re-rating must replace, not add: %v", res.Body)
	}
	got := expect(t, do(t, r, http.MethodGet, "/api/v1/posts/1", nil, alice), 200, "get as alice")
	if got.Body["my_rating"] != float64(2) {
		t.Fatalf("my_rating: %v", got.Body)
	}
	if got = expect(t, do(t, r, http.MethodGet, "/api/v1/posts/1", nil, ""), 200, "get anonymous"); got.Body["my_rating"] != nil {
		t.Fatalf("anonymous must not get my_rating: %v", got.Body)
	}
	expect(t, do(t, r, http.MethodGet, "/api/v1/posts/1", nil, "expired-token"), 401, "bad token on optional auth")
	res = expect(t, do(t, r, http.MethodDelete, "/api/v1/posts/1/rating", nil, bob), 200, "bob unrates")
	if res.Body["rating_count"] != float64(1) || res.Body["my_rating"] != nil {
		t.Fatalf("after delete: %v", res.Body)
	}

	// Comments.
	expect(t, do(t, r, http.MethodPost, "/api/v1/posts/1/comments", map[string]string{"content": "hi"}, ""), 401, "anonymous comment")
	expect(t, do(t, r, http.MethodPost, "/api/v1/posts/1/comments", map[string]string{"content": "   "}, alice), 400, "blank comment")
	expect(t, do(t, r, http.MethodPost, "/api/v1/posts/999/comments", map[string]string{"content": "hi"}, alice), 404, "comment on missing post")
	c1 := expect(t, do(t, r, http.MethodPost, "/api/v1/posts/1/comments", map[string]string{"content": "first!"}, alice), 201, "alice comments")
	c1ID := c1.Body["id"].(string)
	expect(t, do(t, r, http.MethodPost, "/api/v1/posts/1/comments", map[string]string{"content": "second"}, bob), 201, "bob comments")

	list := expect(t, do(t, r, http.MethodGet, "/api/v1/posts/1/comments", nil, ""), 200, "list comments")
	items := list.Body["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["content"] != "first!" ||
		items[0].(map[string]any)["author"].(map[string]any)["username"] != "alice.user" {
		t.Fatalf("comments oldest first with author: %v", list.Body)
	}

	path := "/api/v1/comments/" + c1ID
	expect(t, do(t, r, http.MethodPatch, path, map[string]string{"content": "hacked"}, bob), 403, "edit someone else's comment")
	expect(t, do(t, r, http.MethodPatch, path, map[string]string{"content": "hacked"}, admin), 403, "admin cannot edit others' words")
	if res = expect(t, do(t, r, http.MethodPatch, path, map[string]string{"content": "edited"}, alice), 200, "author edits"); res.Body["content"] != "edited" {
		t.Fatalf("edit: %v", res.Body)
	}
	expect(t, do(t, r, http.MethodPut, path+"/rating", map[string]int{"value": 5}, bob), 200, "rate a comment")
	expect(t, do(t, r, http.MethodPut, "/api/v1/comments/nope/rating", map[string]int{"value": 5}, bob), 404, "rate missing comment")
	expect(t, do(t, r, http.MethodDelete, path, nil, bob), 403, "delete someone else's comment")
	expect(t, do(t, r, http.MethodDelete, path, nil, admin), 204, "admin moderates")
	if n := count(t, db, "ratings", "ratingable_type = 'comment' AND ratingable_id = ?", c1ID); n != 0 {
		t.Fatalf("comment ratings must be deleted with the comment, %d left", n)
	}
	expect(t, do(t, r, http.MethodDelete, path, nil, admin), 404, "already deleted")

	// Deleting the post removes its comments and every related rating.
	c3 := expect(t, do(t, r, http.MethodPost, "/api/v1/posts/1/comments", map[string]string{"content": "third"}, alice), 201, "comment")
	expect(t, do(t, r, http.MethodPut, "/api/v1/comments/"+c3.Body["id"].(string)+"/rating", map[string]int{"value": 3}, bob), 200, "rate")
	expect(t, do(t, r, http.MethodDelete, "/api/v1/posts/1", nil, admin), 204, "delete post")
	expect(t, do(t, r, http.MethodGet, "/api/v1/posts/1", nil, ""), 404, "deleted post")
	if n := count(t, db, "comments", "post_id = ?", "1"); n != 0 {
		t.Fatalf("%d comments left after deleting the post", n)
	}
	if n := count(t, db, "ratings", "1 = 1"); n != 0 {
		t.Fatalf("%d ratings left after deleting the post", n)
	}
}

func TestCommentRateLimitIsPerUser(t *testing.T) {
	r, m, db := newTestEnv(t, 1000, 2)
	admin := signUp(t, r, m, db, "admin.user", true)
	alice := signUp(t, r, m, db, "alice.user", false)
	expect(t, do(t, r, http.MethodPost, "/api/v1/posts", map[string]string{"title": "T", "content": "C"}, admin), 201, "post")
	for i := range 2 {
		expect(t, do(t, r, http.MethodPost, "/api/v1/posts/1/comments", map[string]string{"content": fmt.Sprint(i)}, alice), 201, "comment")
	}
	expect(t, do(t, r, http.MethodPost, "/api/v1/posts/1/comments", map[string]string{"content": "spam"}, alice), 429, "3rd comment")
	expect(t, do(t, r, http.MethodPost, "/api/v1/posts/1/comments", map[string]string{"content": "mine"}, admin), 201, "other user unaffected")
}

func TestKeyValue(t *testing.T) {
	r, m, db := newTestEnv(t, 1000, 100)
	admin := signUp(t, r, m, db, "admin.user", true)
	reader := signUp(t, r, m, db, "reader.user", false)

	expect(t, do(t, r, http.MethodPut, "/api/v1/kv/about_me", map[string]any{"value": "hi"}, ""), 401, "anonymous set")
	expect(t, do(t, r, http.MethodPut, "/api/v1/kv/about_me", map[string]any{"value": "hi"}, reader), 403, "non-admin set")
	expect(t, do(t, r, http.MethodPut, "/api/v1/kv/Bad%20Key", map[string]any{"value": "hi"}, admin), 400, "invalid key")
	expect(t, do(t, r, http.MethodPut, "/api/v1/kv/about_me", map[string]any{}, admin), 400, "missing value")

	expect(t, do(t, r, http.MethodPut, "/api/v1/kv/about_me", map[string]any{"value": "hello", "public": true}, admin), 200, "set public")
	res := expect(t, do(t, r, http.MethodGet, "/api/v1/kv/about_me", nil, ""), 200, "anonymous get public")
	if res.Body["value"] != "hello" || res.Body["public"] != true {
		t.Fatalf("get: %v", res.Body)
	}

	expect(t, do(t, r, http.MethodPut, "/api/v1/kv/secret", map[string]any{"value": "s"}, admin), 200, "set private")
	expect(t, do(t, r, http.MethodGet, "/api/v1/kv/secret", nil, ""), 404, "anonymous get private")
	expect(t, do(t, r, http.MethodGet, "/api/v1/kv/secret", nil, reader), 404, "non-admin get private")
	expect(t, do(t, r, http.MethodGet, "/api/v1/kv/secret", nil, admin), 200, "admin get private")
	expect(t, do(t, r, http.MethodGet, "/api/v1/kv/missing", nil, admin), 404, "missing key")

	// Updating without "public" keeps the visibility; "public": false hides it.
	res = expect(t, do(t, r, http.MethodPut, "/api/v1/kv/about_me", map[string]any{"value": "hello v2"}, admin), 200, "update")
	if res.Body["value"] != "hello v2" || res.Body["public"] != true {
		t.Fatalf("update must keep visibility: %v", res.Body)
	}
	expect(t, do(t, r, http.MethodPut, "/api/v1/kv/about_me", map[string]any{"value": "", "public": false}, admin), 200, "hide")
	expect(t, do(t, r, http.MethodGet, "/api/v1/kv/about_me", nil, ""), 404, "hidden key")
	if n := count(t, db, "generals", "key = ?", "about_me"); n != 1 {
		t.Fatalf("upsert must keep a single row, got %d", n)
	}

	expect(t, do(t, r, http.MethodGet, "/api/v1/kv", nil, reader), 403, "non-admin list")
	list := expect(t, do(t, r, http.MethodGet, "/api/v1/kv", nil, admin), 200, "admin list")
	if items := list.Body["items"].([]any); len(items) != 2 {
		t.Fatalf("list: %v", list.Body)
	}
}

func TestBodySizeLimit(t *testing.T) {
	r, m, db := newTestEnv(t, 1000, 100)
	admin := signUp(t, r, m, db, "admin.user", true)
	huge := strings.Repeat("a", maxBodyBytes+1)
	expect(t, do(t, r, http.MethodPost, "/api/v1/posts", map[string]string{"title": "big", "content": huge}, admin), 400, "body over 1 MB")
	over := strings.Repeat("a", 256<<10+1)
	expect(t, do(t, r, http.MethodPost, "/api/v1/posts", map[string]string{"title": "big", "content": over}, admin), 400, "content over 256 KB")
}
