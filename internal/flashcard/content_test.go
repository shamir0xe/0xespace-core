package flashcard

import (
	"errors"
	"strings"
	"testing"
)

func TestParseContent(t *testing.T) {
	c, err := ParseContent(exampleCard)
	if err != nil {
		t.Fatal(err)
	}
	if c.Term != "amenity" || len(c.Examples) != 2 || len(c.Synonyms) != 2 || len(c.Antonyms) != 1 ||
		!strings.Contains(c.Meaning, "امکانات") {
		t.Fatalf("the prompt's own example must parse: %+v", c)
	}

	fenced := "```json\n{\"term\": \" Haus \", \"meaning\": \"خانه\", \"examples\": [{\"text\": \"\"}, {\"text\": \"Das Haus.\"}]}\n```"
	if c, err = ParseContent(fenced); err != nil || c.Term != "Haus" || len(c.Examples) != 1 {
		t.Fatalf("a fenced answer: %+v %v", c, err)
	}

	many := `{"term": "x", "meaning": "y", "synonyms": [` + strings.Repeat(`{"text": "s"},`, 20) + `{"text": "s"}]}`
	if c, err = ParseContent(many); err != nil || len(c.Synonyms) != maxList {
		t.Fatalf("lists are capped: %d %v", len(c.Synonyms), err)
	}

	for _, bad := range []string{"", "amenity means...", `{"term": "x"}`, `{"meaning": "y"}`, `[1, 2]`} {
		if _, err := ParseContent(bad); !errors.Is(err, errBadAnswer) {
			t.Errorf("%q: got %v", bad, err)
		}
	}
}

func TestCardPrompt(t *testing.T) {
	p := CardPrompt(Persian, German, German)
	for _, want := range []string{"learning German", "in Persian. Translate it into German", "best German translation", "die Wohnung"} {
		if !strings.Contains(p, want) {
			t.Errorf("missing %q", want)
		}
	}
	if p := CardPrompt(English, Persian, English); !strings.Contains(p, "input itself") {
		t.Error("an English card is for the input itself")
	}
}
