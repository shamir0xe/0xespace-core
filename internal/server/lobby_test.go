package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func names(t *testing.T, res response) []string {
	t.Helper()
	items, _ := res.Body["items"].([]any)
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.(map[string]any)["name"].(string)
	}
	return out
}

func lobbyByName(t *testing.T, res response, name string) map[string]any {
	t.Helper()
	for _, it := range res.Body["items"].([]any) {
		if l := it.(map[string]any); l["name"] == name {
			return l
		}
	}
	t.Fatalf("lobby %q not in %v", name, res.Body)
	return nil
}

func say(t *testing.T, r http.Handler, lobby, content, token string) string {
	t.Helper()
	res := expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/"+lobby+"/messages", map[string]string{"content": content}, token), 201, "say "+content)
	return res.Body["id"].(string)
}

func TestLobbyCreateLimitAndNames(t *testing.T) {
	r, m, db := newTestEnv(t, 1000, 100)
	alice := signUp(t, r, m, db, "alice.cooper", false)
	create := func(name string, private bool) response {
		return do(t, r, http.MethodPost, "/api/v1/lobbies", map[string]any{"name": name, "is_private": private}, alice)
	}

	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies", map[string]any{"name": "devs"}, ""), 401, "anonymous create")
	for _, bad := range []string{"ab", "-devs", "devs-", "dev s", "events", "unread", strings.Repeat("a", 33)} {
		if res := create(bad, false); res.Code != 400 {
			t.Fatalf("name %q: got %d", bad, res.Code)
		}
	}
	got := expect(t, create("Book-Club", false), 201, "create")
	if got.Body["name"] != "book-club" || got.Body["role"] != "owner" || got.Body["member_count"] != float64(1) {
		t.Fatalf("unexpected lobby: %v", got.Body)
	}
	if errCode(create("book-club", true)) != "name_taken" {
		t.Fatal("duplicate names must be refused")
	}
	for i := 2; i <= 5; i++ {
		expect(t, create(fmt.Sprintf("room-%d", i), i%2 == 0), 201, "create up to the limit")
	}
	if res := create("room-6", false); res.Code != 409 || errCode(res) != "lobby_limit" {
		t.Fatalf("sixth open lobby: %d %v", res.Code, res.Body)
	}
	// Closing one frees a slot; a closed lobby can't be reopened (or closed twice).
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/room-3/close", nil, alice), 200, "close")
	if res := do(t, r, http.MethodPost, "/api/v1/lobbies/room-3/close", nil, alice); errCode(res) != "lobby_closed" {
		t.Fatalf("close twice: %v", res.Body)
	}
	expect(t, create("room-6", false), 201, "create after closing")
	// The closed lobby keeps its name.
	if errCode(create("room-3", false)) != "name_taken" {
		t.Fatal("a closed lobby's name stays taken")
	}
}

func TestLobbyAccessRules(t *testing.T) {
	r, m, db := newTestEnv(t, 1000, 100)
	alice := signUp(t, r, m, db, "alice.cooper", false)
	bob := signUp(t, r, m, db, "bob.dylan1", false)
	carol := signUp(t, r, m, db, "carol.king1", false)
	admin := signUp(t, r, m, db, "admin.user", true)
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies", map[string]any{"name": "open-room"}, alice), 201, "public")
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies", map[string]any{"name": "secret", "is_private": true}, alice), 201, "private")
	say(t, r, "open-room", "hello world", alice)
	say(t, r, "secret", "psst", alice)

	// Public: anyone reads, members write.
	expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies/open-room/messages", nil, ""), 200, "guest reads public")
	if res := do(t, r, http.MethodPost, "/api/v1/lobbies/open-room/messages", map[string]string{"content": "hi"}, bob); errCode(res) != "not_member" {
		t.Fatalf("non-member write: %v", res.Body)
	}
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/open-room/join", nil, bob), 200, "join public")
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/open-room/join", nil, bob), 200, "join twice")
	say(t, r, "open-room", "hi alice", bob)
	if res := do(t, r, http.MethodPost, "/api/v1/lobbies/open-room/messages", map[string]string{"content": "  "}, bob); res.Code != 400 {
		t.Fatalf("blank message: %d", res.Code)
	}

	// Private: invisible to others, joined only by invite from the owner or an admin.
	expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies/secret", nil, bob), 404, "private hidden")
	expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies/secret/messages", nil, ""), 404, "private hidden from guests")
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/secret/join", nil, bob), 404, "join private")
	list := expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies", nil, bob), 200, "list")
	if strings.Contains(strings.Join(names(t, list), ","), "secret") {
		t.Fatalf("private lobby listed to a non-member: %v", names(t, list))
	}
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/open-room/invites", map[string]string{"username": "carol.king1"}, alice), 409, "invite to public")
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/secret/invites", map[string]string{"username": "nobody"}, alice), 404, "invite unknown user")
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/secret/invites", map[string]string{"username": "bob.dylan1"}, alice), 200, "owner invites")
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/secret/invites", map[string]string{"username": "carol.king1"}, bob), 403, "member invites")
	expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies/secret", nil, admin), 200, "admin sees private")
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/secret/invites", map[string]string{"username": "carol.king1"}, admin), 200, "admin invites")
	say(t, r, "secret", "thanks for the invite", bob)
	members := expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies/secret/members", nil, carol), 200, "members")
	if members.Body["total"] != float64(3) || members.Body["items"].([]any)[0].(map[string]any)["role"] != "owner" {
		t.Fatalf("members: %v", members.Body)
	}

	// Leaving and closing.
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/secret/leave", nil, alice), 409, "owner leaves")
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/secret/leave", nil, carol), 204, "member leaves")
	expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies/secret", nil, carol), 404, "gone after leaving")
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/open-room/close", nil, bob), 403, "member closes")
	closed := expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/open-room/close", nil, admin), 200, "admin closes")
	if closed.Body["closed"] != true {
		t.Fatalf("closed: %v", closed.Body)
	}
	if res := do(t, r, http.MethodPost, "/api/v1/lobbies/open-room/messages", map[string]string{"content": "x"}, bob); errCode(res) != "lobby_closed" {
		t.Fatalf("write to closed: %v", res.Body)
	}
	if res := do(t, r, http.MethodPost, "/api/v1/lobbies/open-room/join", nil, carol); errCode(res) != "lobby_closed" {
		t.Fatalf("join closed: %v", res.Body)
	}
	expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies/open-room/messages", nil, bob), 200, "closed stays readable")
	// Closed lobbies leave the public list but stay in their members' lists.
	if strings.Contains(strings.Join(names(t, expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies", nil, carol), 200, "list")), ","), "open-room") {
		t.Fatal("closed lobby listed to a non-member")
	}
	lobbyByName(t, expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies?mine=true", nil, bob), 200, "mine"), "open-room")
}

func TestLobbyMessagePages(t *testing.T) {
	r, m, db := newTestEnv(t, 1000, 100)
	alice := signUp(t, r, m, db, "alice.cooper", false)
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies", map[string]any{"name": "talk"}, alice), 201, "create")
	ids := make([]string, 7)
	for i := range ids {
		ids[i] = say(t, r, "talk", fmt.Sprintf("m%d", i), alice)
	}
	contents := func(res response) string {
		var out []string
		for _, it := range res.Body["items"].([]any) {
			out = append(out, it.(map[string]any)["content"].(string))
		}
		return strings.Join(out, ",")
	}

	newest := expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies/talk/messages?limit=3", nil, ""), 200, "newest")
	if contents(newest) != "m4,m5,m6" || newest.Body["has_more"] != true {
		t.Fatalf("newest page: %s %v", contents(newest), newest.Body["has_more"])
	}
	older := expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies/talk/messages?limit=3&before="+ids[4], nil, ""), 200, "older")
	if contents(older) != "m1,m2,m3" || older.Body["has_more"] != true {
		t.Fatalf("older page: %s", contents(older))
	}
	oldest := expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies/talk/messages?limit=3&before="+ids[1], nil, ""), 200, "oldest")
	if contents(oldest) != "m0" || oldest.Body["has_more"] != false {
		t.Fatalf("oldest page: %s %v", contents(oldest), oldest.Body["has_more"])
	}
	after := expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies/talk/messages?limit=2&after="+ids[3], nil, ""), 200, "after")
	if contents(after) != "m4,m5" || after.Body["has_more"] != true {
		t.Fatalf("after page: %s", contents(after))
	}
	first := after.Body["items"].([]any)[0].(map[string]any)
	if first["lobby"] != "talk" || first["author"].(map[string]any)["username"] != "alice.cooper" {
		t.Fatalf("message shape: %v", first)
	}
	expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies/talk/messages?before=nope", nil, ""), 400, "bad cursor")
	expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies/talk/messages?limit=101", nil, ""), 400, "bad limit")
}

func TestLobbyUnreadAndOrder(t *testing.T) {
	r, m, db := newTestEnv(t, 1000, 100)
	alice := signUp(t, r, m, db, "alice.cooper", false)
	bob := signUp(t, r, m, db, "bob.dylan1", false)
	for _, name := range []string{"first", "second", "third"} {
		expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies", map[string]any{"name": name}, alice), 201, "create "+name)
	}
	say(t, r, "first", "old history", alice)
	// Newest lobby first until a message moves one to the top.
	if got := strings.Join(names(t, do(t, r, http.MethodGet, "/api/v1/lobbies", nil, "")), ","); got != "first,third,second" {
		t.Fatalf("order after a message: %s", got)
	}

	// Joining starts with the history read.
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/first/join", nil, bob), 200, "join first")
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/second/join", nil, bob), 200, "join second")
	unread := expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies/unread", nil, bob), 200, "unread")
	if unread.Body["total"] != float64(0) {
		t.Fatalf("history counted as unread: %v", unread.Body)
	}

	say(t, r, "second", "one", alice)
	last := say(t, r, "second", "two", alice)
	say(t, r, "first", "three", alice)
	unread = expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies/unread", nil, bob), 200, "unread")
	items := unread.Body["items"].([]any)
	if unread.Body["total"] != float64(3) || len(items) != 2 ||
		items[0].(map[string]any)["name"] != "first" || items[1].(map[string]any)["unread"] != float64(2) {
		t.Fatalf("unread: %v", unread.Body)
	}
	// Writing in a lobby means having read it: own messages and older ones aren't unread.
	say(t, r, "first", "mine", bob)
	unread = expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies/unread", nil, bob), 200, "unread")
	if unread.Body["total"] != float64(2) || len(unread.Body["items"].([]any)) != 1 {
		t.Fatalf("unread after writing: %v", unread.Body)
	}
	if l := lobbyByName(t, expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies", nil, bob), 200, "list"), "second"); l["unread"] != float64(2) {
		t.Fatalf("unread in the list: %v", l)
	}

	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/second/read", map[string]string{"message_id": last}, bob), 204, "read up to")
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/first/read", nil, bob), 204, "read all")
	if res := expect(t, do(t, r, http.MethodGet, "/api/v1/lobbies/unread", nil, bob), 200, "unread"); res.Body["total"] != float64(0) {
		t.Fatalf("after reading: %v", res.Body)
	}
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/third/read", nil, bob), 403, "read without joining")
}

// sseReader reads named events from a server-sent event stream.
type sseReader struct {
	t      *testing.T
	events chan [2]string
}

func openStream(t *testing.T, ctx context.Context, url, token string) *sseReader {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream %s: %d %s", url, res.StatusCode, res.Header.Get("Content-Type"))
	}
	s := &sseReader{t: t, events: make(chan [2]string, 16)}
	go func() {
		sc := bufio.NewScanner(res.Body)
		var name string
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				s.events <- [2]string{name, strings.TrimPrefix(line, "data: ")}
			}
		}
		close(s.events)
	}()
	s.next("ready")
	return s
}

func (s *sseReader) next(want string) map[string]any {
	s.t.Helper()
	select {
	case ev, ok := <-s.events:
		if !ok {
			s.t.Fatalf("stream ended, want %q", want)
		}
		if ev[0] != want {
			s.t.Fatalf("got event %q (%s), want %q", ev[0], ev[1], want)
		}
		var data map[string]any
		if err := json.Unmarshal([]byte(ev[1]), &data); err != nil {
			s.t.Fatal(err)
		}
		return data
	case <-time.After(5 * time.Second):
		s.t.Fatalf("no %q event", want)
		return nil
	}
}

func TestLobbyEventStreams(t *testing.T) {
	r, m, db := newTestEnv(t, 1000, 100)
	alice := signUp(t, r, m, db, "alice.cooper", false)
	bob := signUp(t, r, m, db, "bob.dylan1", false)
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies", map[string]any{"name": "live"}, alice), 201, "create")
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies", map[string]any{"name": "hidden", "is_private": true}, alice), 201, "create private")
	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/live/join", nil, bob), 200, "join")

	// Streams outlive the server's write timeout.
	srv := httptest.NewUnstartedServer(r)
	srv.Config.WriteTimeout = 300 * time.Millisecond
	srv.Start()
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/lobbies/hidden/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("private stream for a guest: %d", resp.StatusCode)
	}

	room := openStream(t, ctx, srv.URL+"/api/v1/lobbies/live/events", "") // a guest watching
	inbox := openStream(t, ctx, srv.URL+"/api/v1/lobbies/events", bob)

	time.Sleep(500 * time.Millisecond)
	say(t, r, "live", "hello bob", alice)
	if msg := room.next("message"); msg["content"] != "hello bob" || msg["author"].(map[string]any)["username"] != "alice.cooper" {
		t.Fatalf("room event: %v", msg)
	}
	if note := inbox.next("message"); note["lobby"] != "live" || note["author"] != "alice.cooper" {
		t.Fatalf("notification: %v", note)
	}

	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/hidden/invites", map[string]string{"username": "bob.dylan1"}, alice), 200, "invite")
	if note := inbox.next("invited"); note["lobby"] != "hidden" || note["by"] != "alice.cooper" {
		t.Fatalf("invite notification: %v", note)
	}

	expect(t, do(t, r, http.MethodPost, "/api/v1/lobbies/live/close", nil, alice), 200, "close")
	room.next("closed")
	inbox.next("closed")
}
