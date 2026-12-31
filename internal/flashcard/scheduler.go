package flashcard

import (
	"math"
	"time"
)

// States of a card, as in Anki.
const (
	StateNew        = "new"
	StateLearning   = "learning"
	StateReview     = "review"
	StateRelearning = "relearning"
)

// Rating is the answer button: Again, Hard, Good or Easy.
type Rating int

const (
	Again Rating = 1
	Hard  Rating = 2
	Good  Rating = 3
	Easy  Rating = 4
)

func (r Rating) Valid() bool { return r >= Again && r <= Easy }

const day = 24 * time.Hour

// Sched is a card's scheduling state.
type Sched struct {
	State string
	// Step is the position in the (re)learning steps.
	Step int
	// Ease multiplies the interval on Good; 2.5 = 250%.
	Ease float64
	// IntervalDays is the review interval; while relearning, the one the card returns to.
	IntervalDays int
	Due          time.Time
	Reps         int
	Lapses       int
}

// Params are Anki's default deck options for its SM-2 scheduler.
type Params struct {
	LearningSteps   []time.Duration
	RelearningSteps []time.Duration
	GraduatingDays  int
	EasyDays        int
	StartEase       float64
	MinEase         float64
	HardFactor      float64
	EasyBonus       float64
	// LapseFactor scales the interval after a lapse ("new interval", 0 = start again at 1 day).
	LapseFactor float64
	MaxDays     int
}

var DefaultParams = Params{
	LearningSteps:   []time.Duration{time.Minute, 10 * time.Minute},
	RelearningSteps: []time.Duration{10 * time.Minute},
	GraduatingDays:  1,
	EasyDays:        4,
	StartEase:       2.5,
	MinEase:         1.3,
	HardFactor:      1.2,
	EasyBonus:       1.3,
	LapseFactor:     0,
	MaxDays:         36500,
}

// NewSched is a card that was never reviewed.
func (p Params) NewSched(now time.Time) Sched {
	return Sched{State: StateNew, Ease: p.StartEase, Due: now}
}

// hardDelay is Anki's delay for Hard while (re)learning: halfway between the
// first two steps on the first one, 1.5x a single step (at most a day more), or
// the current step again.
func hardDelay(steps []time.Duration, step int) time.Duration {
	switch {
	case step == 0 && len(steps) > 1:
		return (steps[0] + steps[1]) / 2
	case len(steps) == 1:
		return min(steps[0]*3/2, steps[0]+day)
	default:
		return steps[min(step, len(steps)-1)]
	}
}

// roundEase keeps whole percents, as Anki does, so ±0.15 steps don't drift.
func roundEase(e float64) float64 { return math.Round(e*100) / 100 }

func (p Params) days(d int) int { return max(1, min(d, p.MaxDays)) }

// Next is the card's state after answering r at now.
func (p Params) Next(s Sched, r Rating, now time.Time) Sched {
	s.Reps++
	switch s.State {
	case StateReview:
		return p.review(s, r, now)
	case StateRelearning:
		return p.steps(s, r, now, p.RelearningSteps, StateRelearning)
	default: // new or learning
		return p.steps(s, r, now, p.LearningSteps, StateLearning)
	}
}

// steps moves a (re)learning card along its steps until it graduates to review.
func (p Params) steps(s Sched, r Rating, now time.Time, steps []time.Duration, state string) Sched {
	graduate := func(days int) Sched {
		s.State, s.Step, s.IntervalDays = StateReview, 0, p.days(days)
		s.Due = now.Add(time.Duration(s.IntervalDays) * day)
		return s
	}
	relearning := state == StateRelearning
	switch r {
	case Again:
		s.State, s.Step = state, 0
		s.Due = now.Add(steps[0])
	case Hard:
		s.State = state
		s.Due = now.Add(hardDelay(steps, s.Step))
	case Good:
		switch {
		case s.Step+1 < len(steps):
			s.State, s.Step = state, s.Step+1
			s.Due = now.Add(steps[s.Step])
		case relearning:
			return graduate(s.IntervalDays)
		default:
			return graduate(p.GraduatingDays)
		}
	case Easy:
		if relearning {
			return graduate(s.IntervalDays + 1)
		}
		return graduate(p.EasyDays)
	}
	return s
}

// review answers a card in review; late days count toward Good and Easy, as in Anki.
func (p Params) review(s Sched, r Rating, now time.Time) Sched {
	ivl := float64(s.IntervalDays)
	late := math.Max(0, math.Floor(now.Sub(s.Due).Hours()/24))
	ease := s.Ease
	hard := p.days(int(math.Max(ivl+1, math.Round(ivl*p.HardFactor))))
	good := p.days(int(math.Max(float64(hard+1), math.Round((ivl+late/2)*ease))))
	easy := p.days(int(math.Max(float64(good+1), math.Round((ivl+late)*ease*p.EasyBonus))))

	next := 0
	switch r {
	case Again:
		s.Lapses++
		s.Ease = roundEase(math.Max(p.MinEase, ease-0.2))
		s.State, s.Step = StateRelearning, 0
		s.IntervalDays = p.days(int(math.Round(ivl * p.LapseFactor)))
		s.Due = now.Add(p.RelearningSteps[0])
		return s
	case Hard:
		s.Ease = roundEase(math.Max(p.MinEase, ease-0.15))
		next = hard
	case Good:
		next = good
	case Easy:
		s.Ease = roundEase(ease + 0.15)
		next = easy
	}
	s.IntervalDays = next
	s.Due = now.Add(time.Duration(next) * day)
	return s
}

// Previews are how long until the card comes back for each rating, for the buttons.
func (p Params) Previews(s Sched, now time.Time) map[Rating]time.Duration {
	out := map[Rating]time.Duration{}
	for r := Again; r <= Easy; r++ {
		out[r] = p.Next(s, r, now).Due.Sub(now)
	}
	return out
}
