package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/shamir0xe/0xespace-core/internal/ai"
	"github.com/shamir0xe/0xespace-core/internal/config"
	"github.com/shamir0xe/0xespace-core/internal/flashcard"
)

// cardFor is the fake model's card: the input's term, or a German word for the German tests.
func cardFor(_ int, req ai.Request) string {
	input := req.Messages[len(req.Messages)-1].Content
	term := strings.ToLower(input)
	switch input {
	case "خانه":
		term = "Haus"
	case "apartment":
		if strings.Contains(req.Messages[0].Content, "learning German") {
			term = "Wohnung"
		}
	case "flats":
		term = "flat"
	}
	b, _ := json.Marshal(flashcard.Content{
		Term: term, Translation: "ترجمه", Grammar: "noun", IPA: "/x/", SoundsLike: "X",
		Meaning: "معنی " + term, Synonyms: []flashcard.Gloss{{Text: "syn", Meaning: "مترادف"}},
		Examples: []flashcard.Example{{Text: "An example with " + term + ".", Translation: "یک مثال."}},
	})
	return "```json\n" + string(b) + "\n```"
}

func translate(t *testing.T, r http.Handler, token string, body map[string]any) response {
	t.Helper()
	return do(t, r, http.MethodPost, "/api/v1/translate", body, token)
}

func card(res response) map[string]any {
	c, _ := res.Body["card"].(map[string]any)
	return c
}

func TestTranslateMakesEachUsersOwnCards(t *testing.T) {
	fake := &fakeAI{cost: 0.001, reply: cardFor}
	r, m, db := newTestEnvWith(t, 1000, 100, withAI(fake))
	alice := signUp(t, r, m, db, "alice.cooper", false)
	bob := signUp(t, r, m, db, "bob.dylan1", false)

	expect(t, translate(t, r, "", map[string]any{"text": "amenity"}), 401, "anonymous")

	// English to Persian by default; the card is for the English word.
	res := expect(t, translate(t, r, alice, map[string]any{"text": "amenity"}), 200, "translate")
	c := card(res)
	if c["term"] != "amenity" || c["lang"] != "en" || c["lang_name"] != "English" || c["state"] != "new" ||
		res.Body["saved"] != true || res.Body["existing"] != false || res.Body["cost_usd"] != 0.001 {
		t.Fatalf("unexpected translation: %v", res.Body)
	}
	if content := c["content"].(map[string]any); content["meaning"] != "معنی amenity" || len(content["examples"].([]any)) != 1 {
		t.Fatalf("the card holds the AI's fields: %v", content)
	}
	req := fake.last(t)
	system := req.Messages[0].Content
	if !req.JSON || !strings.Contains(system, "learning English") || !strings.Contains(system, "Translate it into Persian") ||
		!strings.Contains(system, `"antonyms"`) || !strings.Contains(system, "amenity") {
		t.Fatalf("unexpected card request: json=%v\n%s", req.JSON, system)
	}

	// Translating it again finds the card, without asking (or paying) the AI.
	res = expect(t, translate(t, r, alice, map[string]any{"text": "  Amenity "}), 200, "again")
	if res.Body["existing"] != true || res.Body["cost_usd"] != 0.0 || fake.calls() != 1 {
		t.Fatalf("an existing card must be free: %v (%d calls)", res.Body, fake.calls())
	}

	// Cards aren't shared: bob gets his own.
	res = expect(t, translate(t, r, bob, map[string]any{"text": "amenity"}), 200, "bob")
	if res.Body["existing"] != false || fake.calls() != 2 || card(res)["id"] == c["id"] {
		t.Fatalf("bob needs his own card: %v", res.Body)
	}

	// Persian to German: the card is for the German side.
	res = expect(t, translate(t, r, alice, map[string]any{"text": "خانه", "from": "persian", "to": "Deutsch"}), 200, "fa→de")
	if c := card(res); c["term"] != "Haus" || c["lang"] != "de" || c["source_text"] != "خانه" {
		t.Fatalf("unexpected fa→de card: %v", c)
	}
	if !strings.Contains(fake.last(t).Messages[0].Content, "best German translation") {
		t.Fatal("the prompt must ask for the German word")
	}
	// Translating the same Persian word again finds it by its source.
	if res = translate(t, r, alice, map[string]any{"text": "خانه", "from": "fa", "to": "de"}); res.Body["existing"] != true {
		t.Fatalf("source lookup: %v", res.Body)
	}
	// English to German: neither is Persian, so the card is for the German word.
	res = expect(t, translate(t, r, alice, map[string]any{"text": "apartment", "from": "en", "to": "german"}), 200, "en→de")
	if c := card(res); c["term"] != "Wohnung" || c["lang"] != "de" {
		t.Fatalf("unexpected en→de card: %v", c)
	}
	// A translation that turns out to be a term the user has: no duplicate.
	expect(t, translate(t, r, alice, map[string]any{"text": "flat"}), 200, "flat")
	if res = translate(t, r, alice, map[string]any{"text": "flats"}); res.Body["existing"] != true || card(res)["term"] != "flat" {
		t.Fatalf("flats is the flat card: %v", res.Body)
	}

	// --no-card translates without saving.
	res = expect(t, translate(t, r, alice, map[string]any{"text": "ephemeral", "save": false}), 200, "no card")
	if res.Body["saved"] != false || card(res)["id"] != nil {
		t.Fatalf("unsaved translation: %v", res.Body)
	}

	list := expect(t, do(t, r, http.MethodGet, "/api/v1/flashcards", nil, alice), 200, "alice's cards").Body
	if list["total"] != float64(4) {
		t.Fatalf("alice has amenity, Haus, Wohnung and flat: %v", list)
	}
	if list := expect(t, do(t, r, http.MethodGet, "/api/v1/flashcards", nil, bob), 200, "bob's cards").Body; list["total"] != float64(1) {
		t.Fatalf("bob sees only his card: %v", list)
	}

	for _, tc := range []struct {
		body map[string]any
		code string
	}{
		{map[string]any{"text": "x", "from": "<b>"}, "invalid_language"},
		{map[string]any{"text": "x", "from": "en", "to": "english"}, "same_language"},
		{map[string]any{"text": strings.Repeat("a", flashcard.MaxInputRunes+1)}, "validation_failed"},
	} {
		if res := translate(t, r, alice, tc.body); res.Code != 400 || errCode(res) != tc.code {
			t.Fatalf("%v: got %d %v", tc.body, res.Code, res.Body)
		}
	}
}

func TestTranslateRetriesABadAnswerAndUsesTheAIBudget(t *testing.T) {
	fake := &fakeAI{cost: 0.2, reply: func(n int, req ai.Request) string {
		if n == 1 {
			return "Sorry, here is your card: amenity means..."
		}
		return cardFor(n, req)
	}}
	r, m, db := newTestEnvWith(t, 1000, 100, withAI(fake))
	alice := signUp(t, r, m, db, "alice.cooper", false)

	res := expect(t, translate(t, r, alice, map[string]any{"text": "amenity"}), 200, "retried")
	if res.Body["cost_usd"] != 0.4 || fake.calls() != 2 {
		t.Fatalf("both answers are paid for: %v", res.Body)
	}
	if s := session(res); s["requests"] != float64(2) {
		t.Fatalf("translations count in the session's AI costs: %v", s)
	}
	// 0.4 of 0.5 spent: one more is allowed, then the shared budget is used up.
	expect(t, translate(t, r, alice, map[string]any{"text": "vivid"}), 200, "under the cap")
	if res := translate(t, r, alice, map[string]any{"text": "brisk"}); errCode(res) != "ai_budget_exceeded" {
		t.Fatalf("over the cap: %v", res.Body)
	}
	if res := ask(t, r, "hi", alice); errCode(res) != "ai_budget_exceeded" {
		t.Fatalf("the chat shares the budget: %v", res.Body)
	}
	// Cards the user has stay free.
	expect(t, translate(t, r, alice, map[string]any{"text": "amenity"}), 200, "existing card over the cap")

	fake.reply = func(int, ai.Request) string { return `{"term": ""}` }
	admin := signUp(t, r, m, db, "carol.king1", true)
	if res := translate(t, r, admin, map[string]any{"text": "anything"}); res.Code != 502 || errCode(res) != "ai_bad_answer" {
		t.Fatalf("two bad answers: %d %v", res.Code, res.Body)
	}
}

func next(t *testing.T, r http.Handler, token string) map[string]any {
	t.Helper()
	return expect(t, do(t, r, http.MethodGet, "/api/v1/flashcards/next", nil, token), 200, "next").Body
}

// wantUpcoming checks the reviews scheduled for after today; nextAt is "" for none.
func wantUpcoming(t *testing.T, body map[string]any, n int, nextAt string) {
	t.Helper()
	up, _ := body["upcoming"].(map[string]any)
	at, _ := up["next_at"].(string)
	if up["count"] != float64(n) || at != nextAt {
		t.Fatalf("upcoming: got %v, want %d at %q", body["upcoming"], n, nextAt)
	}
}

func rate(t *testing.T, r http.Handler, token, id string, rating int) response {
	t.Helper()
	return do(t, r, http.MethodPost, "/api/v1/flashcards/"+id+"/review", map[string]int{"rating": rating}, token)
}

func termOf(body map[string]any) any {
	c, _ := body["card"].(map[string]any)
	return c["term"]
}

func TestFlashcardStudyFollowsAnkiAndStaysPrivate(t *testing.T) {
	r, m, db := newTestEnvWith(t, 1000, 100, withAI(&fakeAI{reply: cardFor}))
	alice := signUp(t, r, m, db, "alice.cooper", false)
	bob := signUp(t, r, m, db, "bob.dylan1", false)
	expect(t, translate(t, r, alice, map[string]any{"text": "amenity"}), 200, "first card")
	expect(t, translate(t, r, alice, map[string]any{"text": "vivid"}), 200, "second card")

	// The start of the (UTC) day, some days from now.
	inDays := func(d int) string {
		return time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, d).Format(time.RFC3339)
	}

	n := next(t, r, alice)
	wantUpcoming(t, n, 0, "")
	if termOf(n) != "amenity" {
		t.Fatalf("new cards come oldest first: %v", n)
	}
	if p := n["previews"].(map[string]any); p["again"] != float64(60) || p["hard"] != float64(330) ||
		p["good"] != float64(600) || p["easy"] != float64(4*86400) {
		t.Fatalf("Anki's buttons for a new card: %v", p)
	}
	if c := n["counts"].(map[string]any); c["new"] != float64(2) || c["learning"] != float64(0) || c["review"] != float64(0) {
		t.Fatalf("counts: %v", c)
	}
	amenity := n["card"].(map[string]any)["id"].(string)

	// Nobody else can see, answer or delete alice's cards.
	if n := next(t, r, bob); n["card"] != nil {
		t.Fatalf("bob has nothing to study: %v", n)
	}
	expect(t, rate(t, r, bob, amenity, 3), 404, "bob answering alice's card")
	expect(t, do(t, r, http.MethodDelete, "/api/v1/flashcards?term=amenity", nil, bob), 404, "bob deleting alice's card")

	expect(t, rate(t, r, alice, amenity, 0), 400, "rating 0")
	expect(t, rate(t, r, alice, amenity, 5), 400, "rating 5")

	// Good: to the 10-minute step; the next card is the other new one.
	res := expect(t, rate(t, r, alice, amenity, 3), 200, "good")
	if rv := res.Body["reviewed"].(map[string]any); rv["state"] != "learning" || rv["reps"] != float64(1) {
		t.Fatalf("after Good: %v", rv)
	}
	if termOf(res.Body) != "vivid" {
		t.Fatalf("then the other new card: %v", res.Body)
	}
	vivid := res.Body["card"].(map[string]any)["id"].(string)
	// Easy graduates it for 4 days; amenity comes back early (learn-ahead), now on its last step.
	res = expect(t, rate(t, r, alice, vivid, 4), 200, "easy")
	if rv := res.Body["reviewed"].(map[string]any); rv["state"] != "review" || rv["interval_days"] != float64(4) {
		t.Fatalf("after Easy: %v", rv)
	}
	wantUpcoming(t, res.Body, 1, inDays(4))
	if termOf(res.Body) != "amenity" || res.Body["previews"].(map[string]any)["good"] != float64(86400) {
		t.Fatalf("amenity again, Good now graduates it: %v", res.Body)
	}
	// Good graduates it to a day; nothing is left today.
	res = expect(t, rate(t, r, alice, amenity, 3), 200, "graduate")
	if res.Body["card"] != nil {
		t.Fatalf("done for today: %v", res.Body)
	}
	if c := res.Body["counts"].(map[string]any); c["new"] != float64(0) || c["learning"] != float64(0) || c["review"] != float64(0) {
		t.Fatalf("counts when done: %v", c)
	}
	wantUpcoming(t, res.Body, 2, inDays(1))
	wantUpcoming(t, next(t, r, bob), 0, "")
	// Once a card's day comes, it moves from upcoming to review.
	if err := db.Exec("UPDATE flashcards SET due_at = ? WHERE id = ?", time.Now().UTC(), amenity).Error; err != nil {
		t.Fatal(err)
	}
	n = next(t, r, alice)
	if c := n["counts"].(map[string]any); c["review"] != float64(1) || termOf(n) != "amenity" {
		t.Fatalf("a due review is counted and served: %v", n)
	}
	wantUpcoming(t, n, 1, inDays(4))
	if n := count(t, db, "flashcard_reviews", "user_id = (SELECT id FROM users WHERE username = 'alice.cooper')"); n != 3 {
		t.Fatalf("every answer is logged, got %d", n)
	}

	del := expect(t, do(t, r, http.MethodDelete, "/api/v1/flashcards?term="+url.QueryEscape("Amenity"), nil, alice), 200, "delete")
	if del.Body["deleted"] != float64(1) || count(t, db, "flashcard_reviews", "1 = 1") != 1 {
		t.Fatalf("deleting a card deletes its reviews: %v", del.Body)
	}
}

func TestFlashcardNewCardsPerDay(t *testing.T) {
	r, m, db := newTestEnvWith(t, 1000, 100, func(d *Deps) {
		d.AI = &fakeAI{reply: cardFor}
		d.Config.Cards = config.Cards{NewPerDay: 1}
	})
	alice := signUp(t, r, m, db, "alice.cooper", false)
	expect(t, translate(t, r, alice, map[string]any{"text": "amenity"}), 200, "first card")
	expect(t, translate(t, r, alice, map[string]any{"text": "vivid"}), 200, "second card")

	n := next(t, r, alice)
	if c := n["counts"].(map[string]any); c["new"] != float64(1) {
		t.Fatalf("one new card a day: %v", c)
	}
	res := expect(t, rate(t, r, alice, n["card"].(map[string]any)["id"].(string), 4), 200, "easy")
	if res.Body["card"] != nil || res.Body["counts"].(map[string]any)["new"] != float64(0) {
		t.Fatalf("the second new card waits for tomorrow: %v", res.Body)
	}
}
