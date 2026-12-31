package flashcard

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Gloss is a word or phrase with its Persian meaning.
type Gloss struct {
	Text    string `json:"text"`
	Meaning string `json:"meaning"`
}

// Example is a sentence in the card's language with its Persian translation.
type Example struct {
	Text        string `json:"text"`
	Translation string `json:"translation"`
}

// Content is what the AI fills in for a card.
type Content struct {
	// Term is the word or phrase in the card's language, in its dictionary form.
	Term string `json:"term"`
	// Translation is the input in the requested --to language: a short gloss.
	Translation string `json:"translation"`
	// Grammar: part of speech and forms, e.g. "noun · die Wohnung, die Wohnungen".
	Grammar    string `json:"grammar"`
	IPA        string `json:"ipa"`
	SoundsLike string `json:"sounds_like"`
	// Meaning is the explanation in Persian.
	Meaning  string    `json:"meaning"`
	Usage    []Gloss   `json:"usage"`
	Synonyms []Gloss   `json:"synonyms"`
	Antonyms []Gloss   `json:"antonyms"`
	Note     string    `json:"note"`
	Examples []Example `json:"examples"`
}

var errBadAnswer = errors.New("the AI's card was not valid")

// Limits on what is kept from an answer, so a runaway model can't store a book.
const (
	maxField = 1000
	maxList  = 6
)

func clip(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxField {
		return string(r[:maxField])
	}
	return s
}

func clipGlosses(in []Gloss) []Gloss {
	out := make([]Gloss, 0, len(in))
	for _, g := range in {
		if g.Text = clip(g.Text); g.Text != "" && len(out) < maxList {
			g.Meaning = clip(g.Meaning)
			out = append(out, g)
		}
	}
	return out
}

// ParseContent reads the AI's JSON answer, tolerating a Markdown code fence around it.
func ParseContent(answer string) (Content, error) {
	s := strings.TrimSpace(answer)
	if strings.HasPrefix(s, "```") {
		s = strings.TrimPrefix(strings.TrimPrefix(s, "```json"), "```")
		s = strings.TrimSuffix(strings.TrimSpace(s), "```")
	}
	var c Content
	if err := json.Unmarshal([]byte(s), &c); err != nil {
		return Content{}, fmt.Errorf("%w: %w", errBadAnswer, err)
	}
	c.Term, c.Translation, c.Grammar = clip(c.Term), clip(c.Translation), clip(c.Grammar)
	c.IPA, c.SoundsLike, c.Meaning, c.Note = clip(c.IPA), clip(c.SoundsLike), clip(c.Meaning), clip(c.Note)
	c.Usage, c.Synonyms, c.Antonyms = clipGlosses(c.Usage), clipGlosses(c.Synonyms), clipGlosses(c.Antonyms)
	examples := make([]Example, 0, len(c.Examples))
	for _, e := range c.Examples {
		if e.Text = clip(e.Text); e.Text != "" && len(examples) < maxList {
			e.Translation = clip(e.Translation)
			examples = append(examples, e)
		}
	}
	c.Examples = examples
	if c.Term == "" || c.Meaning == "" {
		return Content{}, fmt.Errorf("%w: no term or meaning", errBadAnswer)
	}
	if r := []rune(c.Term); len(r) > MaxInputRunes {
		return Content{}, fmt.Errorf("%w: the term is too long", errBadAnswer)
	}
	return c, nil
}

// The expected answer for "amenity", English to Persian. Its Persian has the
// zero-width non-joiners (نیم‌فاصله) that correct Persian writing needs.
//
//nolint:staticcheck // ST1018: the zero-width non-joiners are meant.
const exampleCard = `{
  "term": "amenity",
  "translation": "امکانات رفاهی، تسهیلات",
  "grammar": "noun · plural: amenities (mostly used in the plural)",
  "ipa": "/əˈmiː.nə.ti/ (UK) · /əˈmɛn.ə.t̬i/ (US)",
  "sounds_like": "uh-MEE-nuh-tee (UK) · uh-MEN-uh-tee (US)",
  "meaning": "امکانات رفاهی / تسهیلات: چیزهایی که زندگی در یک مکان را راحت‌تر و دلپذیرتر می‌کنند، مثل فروشگاه، پارک، باشگاه، استخر یا حمل‌ونقل عمومی. معمولاً به شکل جمع amenities می‌آید.",
  "usage": [
    {"text": "local amenities", "meaning": "امکانات محلی (مغازه، مدرسه، پارک و… در نزدیکی)"},
    {"text": "hotel amenities", "meaning": "امکانات هتل (وای‌فای، صبحانه، شامپو و صابون و…)"}
  ],
  "synonyms": [
    {"text": "facilities", "meaning": "امکانات، تأسیسات"},
    {"text": "conveniences", "meaning": "وسایل رفاهی"}
  ],
  "antonyms": [
    {"text": "inconvenience", "meaning": "ناراحتی، دردسر"}
  ],
  "note": "Useful for apartment hunting! Listings often say close to all amenities (نزدیک به همه‌ی امکانات).",
  "examples": [
    {"text": "The flat is small, but it's close to shops, a park, and other amenities.", "translation": "آپارتمان کوچک است، ولی به مغازه‌ها، پارک و دیگر امکانات نزدیک است."},
    {"text": "The hotel's amenities include a gym, a spa, and free Wi-Fi.", "translation": "امکانات هتل شامل باشگاه، اسپا و وای‌فای رایگان است."}
  ]
}`

// CardPrompt is the system prompt for translating from one language to another
// into a card for the card language (which is never Persian).
func CardPrompt(from, to, card Lang) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You write vocabulary flash cards for a native Persian (Farsi) speaker who is learning %s.\n", card.Name)
	fmt.Fprintf(&b, "The user sends a word or phrase in %s. Translate it into %s.\n", from.Name, to.Name)
	if card == from {
		fmt.Fprintf(&b, "The card is for the user's %s input itself: fix its spelling and use its dictionary form (e.g. the singular noun, the infinitive).\n", card.Name)
	} else {
		fmt.Fprintf(&b, "The card is for the best %s translation of the input, in its dictionary form.\n", card.Name)
	}
	fmt.Fprintf(&b, `
Answer with one JSON object and nothing else, with exactly these keys:
- "term": the %[1]s word or phrase of the card. For nouns, without an article.
- "translation": the input translated into %[2]s, short (a few words).
- "grammar": the part of speech and its forms, in English. For German nouns always give the article and the plural ("noun · die Wohnung, die Wohnungen"); for irregular verbs the main forms.
- "ipa": the pronunciation in IPA between slashes. For English give UK and US: "/.../ (UK) · /.../ (US)".
- "sounds_like": a simple respelling in English letters, the stressed syllable in capitals ("uh-MEE-nuh-tee").
- "meaning": the meaning explained in Persian, one to three sentences, with the usual Persian equivalents first.
- "usage": 0 to 4 common phrases or collocations with the term: {"text": in %[1]s, "meaning": in Persian}.
- "synonyms": 0 to 4 similar words in %[1]s: {"text", "meaning" in Persian}.
- "antonyms": 0 to 3 opposite words in %[1]s: {"text", "meaning" in Persian}. Use [] if there is none.
- "note": one short practical tip in English (Persian in parentheses where it helps), or "".
- "examples": 2 or 3 natural, everyday sentences in %[1]s using the term: {"text", "translation" in Persian}.
Write all Persian in Persian script. Don't invent words: if the input isn't a real word or phrase, translate it as best you can and explain in "note".

This is a good card for "amenity" (English to Persian):
%[3]s
`, card.Name, to.Name, exampleCard)
	return b.String()
}
