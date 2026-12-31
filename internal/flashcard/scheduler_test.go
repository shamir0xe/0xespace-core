package flashcard

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

func previews(t *testing.T, s Sched) [4]time.Duration {
	t.Helper()
	p := DefaultParams.Previews(s, t0)
	return [4]time.Duration{p[Again], p[Hard], p[Good], p[Easy]}
}

func days(n int) time.Duration { return time.Duration(n) * day }

func TestNewAndLearningCards(t *testing.T) {
	p := DefaultParams
	s := p.NewSched(t0)
	// Anki's buttons on a new card: 1m, 6m (5.5), 10m, 4d.
	if got, want := previews(t, s), [4]time.Duration{time.Minute, 330 * time.Second, 10 * time.Minute, days(4)}; got != want {
		t.Fatalf("new card: got %v, want %v", got, want)
	}

	s = p.Next(s, Good, t0)
	if s.State != StateLearning || s.Step != 1 || s.Due != t0.Add(10*time.Minute) || s.Reps != 1 {
		t.Fatalf("after Good: %+v", s)
	}
	// On the last step Hard repeats it and Good graduates to a day.
	if got, want := previews(t, s), [4]time.Duration{time.Minute, 10 * time.Minute, days(1), days(4)}; got != want {
		t.Fatalf("second step: got %v, want %v", got, want)
	}
	s = p.Next(s, Good, t0)
	if s.State != StateReview || s.IntervalDays != 1 || s.Due != t0.Add(days(1)) || s.Ease != 2.5 {
		t.Fatalf("graduated: %+v", s)
	}

	// Again on a learning card goes back to the first step.
	s = p.Next(p.Next(p.NewSched(t0), Good, t0), Again, t0)
	if s.State != StateLearning || s.Step != 0 || s.Due != t0.Add(time.Minute) {
		t.Fatalf("again while learning: %+v", s)
	}
	// Easy graduates at once.
	if s = p.Next(p.NewSched(t0), Easy, t0); s.State != StateReview || s.IntervalDays != 4 {
		t.Fatalf("easy on a new card: %+v", s)
	}
}

func review(ivl int, ease float64, due time.Time) Sched {
	return Sched{State: StateReview, Ease: ease, IntervalDays: ivl, Due: due}
}

func TestReviewIntervals(t *testing.T) {
	// On time, 10 days at 250%: Hard 12 (×1.2), Good 25 (×2.5), Easy 33 (×2.5×1.3).
	if got, want := previews(t, review(10, 2.5, t0)), [4]time.Duration{10 * time.Minute, days(12), days(25), days(33)}; got != want {
		t.Fatalf("on time: got %v, want %v", got, want)
	}
	// 4 days late: Good counts half of them, Easy all.
	if got := previews(t, review(10, 2.5, t0.Add(-days(4)))); got[Good-1] != days(30) || got[Easy-1] != days(46) {
		t.Fatalf("late: got %v", got)
	}
	// Each button is at least a day longer than the one before.
	if got, want := previews(t, review(1, 1.3, t0)), [4]time.Duration{10 * time.Minute, days(2), days(3), days(4)}; got != want {
		t.Fatalf("short interval: got %v, want %v", got, want)
	}

	p := DefaultParams
	if s := p.Next(review(10, 2.5, t0), Hard, t0); s.Ease != 2.35 || s.IntervalDays != 12 {
		t.Fatalf("hard: %+v", s)
	}
	if s := p.Next(review(10, 2.5, t0), Easy, t0); s.Ease != 2.65 || s.IntervalDays != 33 {
		t.Fatalf("easy: %+v", s)
	}
	if s := p.Next(review(30000, 2.5, t0), Good, t0); s.IntervalDays != p.MaxDays {
		t.Fatalf("intervals are capped: %+v", s)
	}
}

func TestLapseAndRelearning(t *testing.T) {
	p := DefaultParams
	s := p.Next(review(10, 2.5, t0), Again, t0)
	if s.State != StateRelearning || s.Lapses != 1 || s.Ease != 2.3 || s.IntervalDays != 1 || s.Due != t0.Add(10*time.Minute) {
		t.Fatalf("lapse: %+v", s)
	}
	// One relearning step: Hard is 1.5× it, Good returns to review at the new interval, Easy a day more.
	if got, want := previews(t, s), [4]time.Duration{10 * time.Minute, 15 * time.Minute, days(1), days(2)}; got != want {
		t.Fatalf("relearning: got %v, want %v", got, want)
	}
	if back := p.Next(s, Good, t0); back.State != StateReview || back.IntervalDays != 1 || back.Lapses != 1 {
		t.Fatalf("relearned: %+v", back)
	}
	// The ease never drops below 130%.
	if s := p.Next(review(5, 1.3, t0), Again, t0); s.Ease != 1.3 {
		t.Fatalf("ease floor: %+v", s)
	}
}

func TestLanguages(t *testing.T) {
	for in, want := range map[string]string{
		"en": "en", "English": "en", "persian": "fa", "Farsi": "fa", "فارسی": "fa",
		"de": "de", "Deutsch": "de", "german": "de", "Swedish": "swedish",
	} {
		l, err := ParseLang(in)
		if err != nil || l.Code != want {
			t.Errorf("ParseLang(%q) = %v, %v; want %s", in, l, err, want)
		}
	}
	if l, _ := ParseLang("swedish"); l.Name != "Swedish" {
		t.Errorf("other languages keep their name: %v", l)
	}
	for _, bad := range []string{"", "x", "en1", "<b>", "a very long language name that goes on"} {
		if _, err := ParseLang(bad); err == nil {
			t.Errorf("ParseLang(%q) must fail", bad)
		}
	}
	for _, tc := range []struct{ from, to, card Lang }{
		{English, Persian, English}, // the default: an English card
		{Persian, German, German},   // the side that isn't Persian
		{English, German, German},   // neither: the language you translate into
	} {
		if got := CardLang(tc.from, tc.to); got != tc.card {
			t.Errorf("CardLang(%s, %s) = %s, want %s", tc.from.Code, tc.to.Code, got.Code, tc.card.Code)
		}
	}
}
