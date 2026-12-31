// Package flashcard turns translations into per-user vocabulary cards (filled
// in by the AI) and schedules their reviews with Anki's SM-2 algorithm.
package flashcard

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
)

// Lang is a language as stored (Code) and as shown and sent to the AI (Name).
type Lang struct {
	Code string
	Name string
}

// Persian is what the cards are explained in: their back side.
var Persian = Lang{"fa", "Persian"}

var (
	English = Lang{"en", "English"}
	German  = Lang{"de", "German"}
)

var known = func() map[string]Lang {
	m := map[string]Lang{}
	add := func(l Lang, aliases ...string) {
		m[l.Code] = l
		m[strings.ToLower(l.Name)] = l
		for _, a := range aliases {
			m[a] = l
		}
	}
	add(Persian, "farsi", "fārsi", "فارسی", "pes")
	add(English, "eng")
	add(German, "deutsch", "ger", "deu", "aleman")
	add(Lang{"fr", "French"}, "français", "francais")
	add(Lang{"es", "Spanish"}, "español", "espanol")
	add(Lang{"it", "Italian"}, "italiano")
	add(Lang{"nl", "Dutch"}, "nederlands")
	add(Lang{"pt", "Portuguese"}, "português")
	add(Lang{"ru", "Russian"})
	add(Lang{"tr", "Turkish"}, "türkçe")
	add(Lang{"ar", "Arabic"}, "عربی")
	add(Lang{"zh", "Chinese"}, "mandarin")
	add(Lang{"ja", "Japanese"})
	add(Lang{"ko", "Korean"})
	return m
}()

var otherLang = regexp.MustCompile(`^\p{L}[\p{L} -]{1,29}$`)

var ErrInvalidLang = errors.New("unknown language")

// ParseLang accepts a code or a name ("de", "Deutsch", "german"); any other
// language name is passed on to the AI as it is.
func ParseLang(s string) (Lang, error) {
	key := strings.ToLower(strings.TrimSpace(s))
	if l, ok := known[key]; ok {
		return l, nil
	}
	if !otherLang.MatchString(key) {
		return Lang{}, ErrInvalidLang
	}
	r := []rune(key)
	r[0] = unicode.ToUpper(r[0])
	return Lang{Code: key, Name: string(r)}, nil
}

// CardLang is the language a translation's card is for: the side that isn't
// Persian, or the target when neither is (you learn the language you translate into).
func CardLang(from, to Lang) Lang {
	if to == Persian {
		return from
	}
	return to
}
