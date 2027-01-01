package flashcard

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/oklog/ulid/v2"
	"gorm.io/gorm"

	"github.com/shamir0xe/0xespace-core/internal/ai"
	"github.com/shamir0xe/0xespace-core/internal/httpx"
	"github.com/shamir0xe/0xespace-core/internal/user"
)

// MaxInputRunes caps what can be translated: a word or a phrase.
const MaxInputRunes = 200

// cardMaxTokens leaves room for a full card in every field.
const cardMaxTokens = 1500

type Handler struct {
	db      *gorm.DB
	repo    *Repository
	ai      *ai.Service
	tokenID func(*gin.Context) string
	params  Params
	queue   Queue
	now     func() time.Time
}

// NewHandler serves the translator and the cards. newPerDay limits the new cards studied a day.
func NewHandler(db *gorm.DB, svc *ai.Service, tokenID func(*gin.Context) string, newPerDay int) *Handler {
	return &Handler{
		db: db, repo: NewRepository(db), ai: svc, tokenID: tokenID, params: DefaultParams,
		queue: Queue{LearnAhead: 20 * time.Minute, NewPerDay: newPerDay}, now: time.Now,
	}
}

type Middlewares struct {
	Auth    gin.HandlerFunc // requires a logged-in user
	AILimit gin.HandlerFunc // shared with the chat: limits AI calls per user
}

func (h *Handler) Register(rg *gin.RouterGroup, mw Middlewares) {
	rg.POST("/translate", mw.Auth, mw.AILimit, h.translate)
	rg.GET("/flashcards", mw.Auth, h.list)
	rg.DELETE("/flashcards", mw.Auth, h.deleteTerm)
	rg.GET("/flashcards/next", mw.Auth, h.next)
	rg.POST("/flashcards/:id/review", mw.Auth, h.review)
}

type cardJSON struct {
	ID         string  `json:"id,omitempty"`
	Lang       string  `json:"lang"`
	LangName   string  `json:"lang_name"`
	Term       string  `json:"term"`
	SourceLang string  `json:"source_lang"`
	SourceText string  `json:"source_text"`
	Content    Content `json:"content"`
	// Scheduling; absent for a translation that wasn't saved.
	State        string     `json:"state,omitempty"`
	DueAt        *time.Time `json:"due_at,omitempty"`
	IntervalDays int        `json:"interval_days"`
	Ease         float64    `json:"ease,omitempty"`
	Reps         int        `json:"reps"`
	Lapses       int        `json:"lapses"`
	CreatedAt    *time.Time `json:"created_at,omitempty"`
}

func langName(code string) string {
	if l, err := ParseLang(code); err == nil {
		return l.Name
	}
	return code
}

func toJSON(c *Card) cardJSON {
	var content Content
	_ = json.Unmarshal([]byte(c.Content), &content)
	out := cardJSON{
		ID: c.ID, Lang: c.Lang, LangName: langName(c.Lang), Term: c.Term,
		SourceLang: c.SourceLang, SourceText: c.SourceText, Content: content,
		State: c.State, IntervalDays: c.IntervalDays, Ease: c.Ease, Reps: c.Reps, Lapses: c.Lapses,
	}
	if c.ID != "" {
		out.DueAt, out.CreatedAt = &c.DueAt, &c.CreatedAt
	}
	return out
}

func badRequest(code, msg string) error { return httpx.NewError(http.StatusBadRequest, code, msg) }

func (h *Handler) translate(c *gin.Context) {
	var req struct {
		Text string `json:"text" binding:"required"`
		From string `json:"from"`
		To   string `json:"to"`
		// Save defaults to true: every translation becomes a card.
		Save *bool `json:"save"`
	}
	if !httpx.BindJSON(c, &req) {
		return
	}
	text := strings.Join(strings.Fields(req.Text), " ")
	if text == "" || utf8.RuneCountInString(text) > MaxInputRunes {
		httpx.Abort(c, badRequest("validation_failed", "text must be 1 to 200 characters"))
		return
	}
	from, to := English, Persian
	for _, l := range []struct {
		in  string
		out *Lang
	}{{req.From, &from}, {req.To, &to}} {
		if strings.TrimSpace(l.in) == "" {
			continue
		}
		lang, err := ParseLang(l.in)
		if err != nil {
			httpx.Abort(c, badRequest("invalid_language", "unknown language: "+l.in))
			return
		}
		*l.out = lang
	}
	if from == to {
		httpx.Abort(c, badRequest("same_language", "--from and --to must differ"))
		return
	}
	save := req.Save == nil || *req.Save
	card := CardLang(from, to)
	ctx := c.Request.Context()
	u := user.Current(c)
	tokenID := h.tokenID(c)

	// A word the user already has costs nothing.
	if existing, err := h.repo.Find(ctx, u.ID, card.Code, from.Code, text); err == nil {
		h.respond(c, existing, true, true, 0, nil)
		return
	} else if !errors.Is(err, ErrNotFound) {
		httpx.Abort(c, err)
		return
	}
	if err := h.ai.Ready(ctx, u); err != nil {
		httpx.Abort(c, ai.ToHTTP(err))
		return
	}

	h.ai.KeepOpen(c)
	var content Content
	var cost float64
	var session *ai.SessionCost
	var parseErr error
	// One retry if the model's answer isn't a valid card.
	for attempt := 0; attempt < 2; attempt++ {
		comp, s, err := h.ai.Complete(ctx, u, tokenID, ai.Request{
			Messages: []ai.Message{
				{Role: ai.RoleSystem, Content: CardPrompt(from, to, card)},
				{Role: ai.RoleUser, Content: text},
			},
			MaxTokens: cardMaxTokens,
			JSON:      true,
		})
		if err != nil {
			_ = c.Error(err)
			httpx.Abort(c, ai.ToHTTP(err))
			return
		}
		cost += comp.Usage.CostUSD
		session = s
		if content, parseErr = ParseContent(comp.Content); parseErr == nil {
			break
		}
		_ = c.Error(parseErr)
	}
	if parseErr != nil {
		httpx.Abort(c, httpx.NewError(http.StatusBadGateway, "ai_bad_answer", "the AI's answer was not a valid card, try again"))
		return
	}

	raw, _ := json.Marshal(content)
	now := h.now().UTC()
	fresh := &Card{
		UserID: u.ID, Lang: card.Code, Term: content.Term, TermKey: TermKey(content.Term),
		SourceLang: from.Code, SourceText: text, Content: string(raw), CreatedAt: now, UpdatedAt: now,
	}
	fresh.SetSched(h.params.NewSched(now))
	if !save {
		fresh.State, fresh.Ease = "", 0
		h.respond(c, fresh, false, false, cost, session)
		return
	}
	// Paid for even if the user stopped waiting: keep the card.
	keep := context.WithoutCancel(ctx)
	fresh.ID = ulid.Make().String()
	created, err := h.repo.Create(keep, fresh)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	if !created {
		// The translation is a term the user already had (e.g. "flats" → "flat").
		existing, err := h.repo.ByTerm(keep, u.ID, card.Code, content.Term)
		if err != nil {
			httpx.Abort(c, err)
			return
		}
		h.respond(c, existing, true, true, cost, session)
		return
	}
	h.respond(c, fresh, true, false, cost, session)
}

func (h *Handler) respond(c *gin.Context, card *Card, saved, existing bool, cost float64, session *ai.SessionCost) {
	ctx := c.Request.Context()
	if ctx.Err() != nil {
		return
	}
	u := user.Current(c)
	var usage ai.UsageJSON
	var err error
	if session != nil {
		usage, err = h.ai.Usage(ctx, u, session)
	} else {
		usage, err = h.ai.SessionUsage(ctx, u, h.tokenID(c))
	}
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	out := toJSON(card)
	c.JSON(http.StatusOK, gin.H{
		"card": out, "translation": out.Content.Translation,
		"saved": saved, "existing": existing, "cost_usd": cost, "usage": usage,
	})
}

func (h *Handler) list(c *gin.Context) {
	p, ok := httpx.BindPage(c)
	if !ok {
		return
	}
	cards, total, err := h.repo.List(c.Request.Context(), user.Current(c).ID, p.Offset(), p.PageSize)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	out := make([]cardJSON, len(cards))
	for i := range cards {
		out[i] = toJSON(&cards[i])
	}
	c.JSON(http.StatusOK, httpx.NewPage(out, p, total))
}

func (h *Handler) deleteTerm(c *gin.Context) {
	term := strings.TrimSpace(c.Query("term"))
	if term == "" {
		httpx.Abort(c, badRequest("validation_failed", "term is required"))
		return
	}
	n, err := h.repo.DeleteTerm(c.Request.Context(), user.Current(c).ID, term)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	if n == 0 {
		httpx.Abort(c, httpx.NewError(http.StatusNotFound, httpx.ErrNotFound.Code, ErrNotFound.Error()))
		return
	}
	c.JSON(http.StatusOK, gin.H{"deleted": n})
}

// previewsJSON are the seconds until the card returns for each button.
func (h *Handler) previewsJSON(card *Card, now time.Time) gin.H {
	p := h.params.Previews(card.Sched(), now)
	return gin.H{
		"again": int64(p[Again].Seconds()), "hard": int64(p[Hard].Seconds()),
		"good": int64(p[Good].Seconds()), "easy": int64(p[Easy].Seconds()),
	}
}

// nextJSON is the card to study now with its buttons' previews, what's left and what's scheduled for later.
func (h *Handler) nextJSON(c *gin.Context) (gin.H, error) {
	now := h.now().UTC()
	ctx, userID := c.Request.Context(), user.Current(c).ID
	card, counts, err := h.repo.Next(ctx, userID, h.queue, now)
	if err != nil {
		return nil, err
	}
	upcoming, err := h.repo.Upcoming(ctx, userID, now)
	if err != nil {
		return nil, err
	}
	out := gin.H{"card": nil, "previews": nil, "counts": counts, "upcoming": upcoming}
	if card != nil {
		out["card"], out["previews"] = toJSON(card), h.previewsJSON(card, now)
	}
	return out, nil
}

func (h *Handler) next(c *gin.Context) {
	out, err := h.nextJSON(c)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// review answers a card (1 Again, 2 Hard, 3 Good, 4 Easy) and returns the next one.
func (h *Handler) review(c *gin.Context) {
	var req struct {
		Rating int `json:"rating" binding:"required"`
	}
	if !httpx.BindJSON(c, &req) {
		return
	}
	rating := Rating(req.Rating)
	if !rating.Valid() {
		httpx.Abort(c, badRequest("validation_failed", "rating must be 1 (again) to 4 (easy)"))
		return
	}
	ctx := c.Request.Context()
	u := user.Current(c)
	var reviewed *Card
	err := h.db.Transaction(func(tx *gorm.DB) error {
		repo := h.repo.WithTx(tx)
		card, err := repo.GetForUpdate(ctx, u.ID, c.Param("id"))
		if err != nil {
			return err
		}
		now := h.now().UTC()
		prev := card.State
		card.SetSched(h.params.Next(card.Sched(), rating, now))
		reviewed = card
		return repo.SaveReview(ctx, card, prev, rating, now)
	})
	if errors.Is(err, ErrNotFound) {
		// Someone else's card looks like a missing one.
		httpx.Abort(c, httpx.NewError(http.StatusNotFound, httpx.ErrNotFound.Code, ErrNotFound.Error()))
		return
	}
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	out, err := h.nextJSON(c)
	if err != nil {
		httpx.Abort(c, err)
		return
	}
	out["reviewed"] = toJSON(reviewed)
	c.JSON(http.StatusOK, out)
}
