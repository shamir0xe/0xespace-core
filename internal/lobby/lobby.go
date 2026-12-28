// Package lobby implements chat rooms: lobbies, their members and messages,
// with live updates over server-sent events.
package lobby

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oklog/ulid/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/shamir0xe/0xespace-core/internal/user"
)

const (
	// MaxOpenPerOwner is how many open lobbies one user may own at a time.
	MaxOpenPerOwner = 5
	maxContentRunes = 2000
)

var (
	ErrNotFound       = errors.New("lobby not found")
	ErrInvalidName    = errors.New("name must be 3-32 lowercase letters, digits or dashes, starting and ending with a letter or digit")
	ErrNameTaken      = errors.New("a lobby with this name already exists")
	ErrLimitReached   = errors.New("you already have 5 open lobbies; close one first")
	ErrClosed         = errors.New("the lobby is closed")
	ErrNotPublic      = errors.New("the lobby is private; ask its owner for an invite")
	ErrNotPrivate     = errors.New("only private lobbies take invites; public ones can be joined")
	ErrNotMember      = errors.New("join the lobby first")
	ErrOwnerLeaving   = errors.New("the owner can't leave; close the lobby instead")
	ErrInvalidContent = errors.New("message must be between 1 and 2000 characters")
	ErrInvalidCursor  = errors.New("before/after must be message ids")
)

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,30}[a-z0-9]$`)

// reserved names collide with the static routes under /lobbies.
var reserved = map[string]bool{"events": true, "unread": true}

func NormalizeName(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if !namePattern.MatchString(s) || reserved[s] {
		return "", ErrInvalidName
	}
	return s, nil
}

func normalizeContent(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || utf8.RuneCountInString(s) > maxContentRunes {
		return "", ErrInvalidContent
	}
	return s, nil
}

// validCursor accepts a ULID, the form of every message id.
func validCursor(s string) bool {
	_, err := ulid.ParseStrict(s)
	return err == nil
}

type Lobby struct {
	ID             string `gorm:"primaryKey"`
	Name           string
	OwnerID        string
	Owner          user.User `gorm:"foreignKey:OwnerID"`
	IsPrivate      bool
	ClosedAt       *time.Time
	LastActivityAt time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (Lobby) TableName() string { return "lobbies" }

func (l *Lobby) BeforeCreate(*gorm.DB) error {
	if l.ID == "" {
		l.ID = ulid.Make().String()
	}
	return nil
}

func (l *Lobby) Closed() bool { return l.ClosedAt != nil }

type Member struct {
	LobbyID    string    `gorm:"primaryKey"`
	UserID     string    `gorm:"primaryKey"`
	User       user.User `gorm:"foreignKey:UserID"`
	LastReadID string
	JoinedAt   time.Time
}

func (Member) TableName() string { return "lobby_members" }

type Message struct {
	ID        string `gorm:"primaryKey"`
	LobbyID   string
	UserID    string
	User      user.User `gorm:"foreignKey:UserID"`
	Content   string
	CreatedAt time.Time
}

func (Message) TableName() string { return "lobby_messages" }

func (m *Message) BeforeCreate(*gorm.DB) error {
	if m.ID == "" {
		m.ID = ulid.Make().String()
	}
	return nil
}

// Role of the viewer in a lobby.
const (
	RoleOwner  = "owner"
	RoleMember = "member"
	RoleNone   = ""
)

// Public is the lobby representation returned by the API.
type Public struct {
	ID             string      `json:"id"`
	Name           string      `json:"name"`
	IsPrivate      bool        `json:"is_private"`
	Closed         bool        `json:"closed"`
	ClosedAt       *time.Time  `json:"closed_at"`
	Owner          user.Author `json:"owner"`
	MemberCount    int64       `json:"member_count"`
	Role           string      `json:"role"`
	Unread         int64       `json:"unread"`
	LastActivityAt time.Time   `json:"last_activity_at"`
	CreatedAt      time.Time   `json:"created_at"`
}

// PublicMessage is the message representation returned by the API and streams.
type PublicMessage struct {
	ID        string      `json:"id"`
	Lobby     string      `json:"lobby"`
	Content   string      `json:"content"`
	Author    user.Author `json:"author"`
	CreatedAt time.Time   `json:"created_at"`
}

func (m *Message) Public(lobbyName string) PublicMessage {
	return PublicMessage{ID: m.ID, Lobby: lobbyName, Content: m.Content, Author: m.User.Author(), CreatedAt: m.CreatedAt}
}

// PublicMember is a member as listed by the API.
type PublicMember struct {
	user.Author
	Role     string    `json:"role"`
	JoinedAt time.Time `json:"joined_at"`
}

type Repository struct {
	db *gorm.DB
}

func NewRepository(db *gorm.DB) *Repository { return &Repository{db: db} }

func (r *Repository) WithTx(tx *gorm.DB) *Repository { return &Repository{db: tx} }

func (r *Repository) FindByName(ctx context.Context, name string) (*Lobby, error) {
	var l Lobby
	err := r.db.WithContext(ctx).Preload("Owner").First(&l, "name = ?", strings.ToLower(name)).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &l, nil
}

// Create adds a lobby with its owner as the first member, enforcing the
// per-owner limit; it must run inside a transaction.
func (r *Repository) Create(ctx context.Context, l *Lobby) error {
	db := r.db.WithContext(ctx)
	// Lock the owner's row so concurrent creates can't pass the limit together.
	if err := db.Exec("SELECT id FROM users WHERE id = ? FOR UPDATE", l.OwnerID).Error; err != nil {
		return err
	}
	var taken int64
	if err := db.Model(&Lobby{}).Where("name = ?", l.Name).Count(&taken).Error; err != nil {
		return err
	}
	if taken > 0 {
		return ErrNameTaken
	}
	var open int64
	if err := db.Model(&Lobby{}).Where("owner_id = ? AND closed_at IS NULL", l.OwnerID).Count(&open).Error; err != nil {
		return err
	}
	if open >= MaxOpenPerOwner {
		return ErrLimitReached
	}
	now := time.Now().UTC()
	l.LastActivityAt = now
	if err := db.Omit("Owner").Create(l).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return ErrNameTaken
		}
		return err
	}
	if err := db.Create(&Member{LobbyID: l.ID, UserID: l.OwnerID, JoinedAt: now}).Error; err != nil {
		return err
	}
	return db.First(&l.Owner, "id = ?", l.OwnerID).Error
}

// Visible returns a page of the lobbies a viewer sees: the open public ones
// and every one they are a member of (only the latter with mine), most
// recently active first.
func (r *Repository) Visible(ctx context.Context, viewerID string, mine bool, offset, limit int) ([]Lobby, int64, error) {
	db := r.db.WithContext(ctx).Model(&Lobby{})
	member := r.db.Model(&Member{}).Select("lobby_id").Where("user_id = ?", viewerID)
	if mine {
		db = db.Where("id IN (?)", member)
	} else {
		db = db.Where("(NOT is_private AND closed_at IS NULL) OR id IN (?)", member)
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var items []Lobby
	err := db.Preload("Owner").Order("last_activity_at DESC, id DESC").Offset(offset).Limit(limit).Find(&items).Error
	return items, total, err
}

func (r *Repository) Membership(ctx context.Context, lobbyID, userID string) (*Member, error) {
	var m Member
	err := r.db.WithContext(ctx).First(&m, "lobby_id = ? AND user_id = ?", lobbyID, userID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// AddMember is a no-op for existing members.
func (r *Repository) AddMember(ctx context.Context, lobbyID, userID, lastReadID string) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&Member{
		LobbyID: lobbyID, UserID: userID, LastReadID: lastReadID, JoinedAt: time.Now().UTC(),
	}).Error
}

func (r *Repository) RemoveMember(ctx context.Context, lobbyID, userID string) error {
	return r.db.WithContext(ctx).Delete(&Member{}, "lobby_id = ? AND user_id = ?", lobbyID, userID).Error
}

func (r *Repository) MemberIDs(ctx context.Context, lobbyID string) ([]string, error) {
	var ids []string
	err := r.db.WithContext(ctx).Model(&Member{}).Where("lobby_id = ?", lobbyID).Pluck("user_id", &ids).Error
	return ids, err
}

func (r *Repository) Members(ctx context.Context, lobbyID string, offset, limit int) ([]Member, int64, error) {
	db := r.db.WithContext(ctx).Model(&Member{}).Where("lobby_id = ?", lobbyID)
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var items []Member
	err := db.Preload("User").Order("joined_at ASC, user_id ASC").Offset(offset).Limit(limit).Find(&items).Error
	return items, total, err
}

// MemberCounts maps lobby ids to their number of members.
func (r *Repository) MemberCounts(ctx context.Context, lobbyIDs []string) (map[string]int64, error) {
	out := make(map[string]int64, len(lobbyIDs))
	if len(lobbyIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		LobbyID string
		N       int64
	}
	err := r.db.WithContext(ctx).Model(&Member{}).Select("lobby_id, count(*) AS n").
		Where("lobby_id IN ?", lobbyIDs).Group("lobby_id").Scan(&rows).Error
	for _, row := range rows {
		out[row.LobbyID] = row.N
	}
	return out, err
}

// Memberships maps lobby ids to the viewer's membership, for those they are in.
func (r *Repository) Memberships(ctx context.Context, lobbyIDs []string, userID string) (map[string]bool, error) {
	out := make(map[string]bool, len(lobbyIDs))
	if len(lobbyIDs) == 0 || userID == "" {
		return out, nil
	}
	var ids []string
	err := r.db.WithContext(ctx).Model(&Member{}).Where("user_id = ? AND lobby_id IN ?", userID, lobbyIDs).
		Pluck("lobby_id", &ids).Error
	for _, id := range ids {
		out[id] = true
	}
	return out, err
}

// UnreadCounts maps lobby ids to the messages from others the user hasn't read
// yet, in the given lobbies or (lobbyIDs nil) in all of theirs.
func (r *Repository) UnreadCounts(ctx context.Context, userID string, lobbyIDs []string) (map[string]int64, error) {
	out := make(map[string]int64)
	if userID == "" || (lobbyIDs != nil && len(lobbyIDs) == 0) {
		return out, nil
	}
	db := r.db.WithContext(ctx).Table("lobby_messages AS msg").
		Select("msg.lobby_id, count(*) AS n").
		Joins("JOIN lobby_members AS m ON m.lobby_id = msg.lobby_id AND m.user_id = ?", userID).
		Where("msg.id > m.last_read_id AND msg.user_id <> ?", userID)
	if lobbyIDs != nil {
		db = db.Where("msg.lobby_id IN ?", lobbyIDs)
	}
	var rows []struct {
		LobbyID string
		N       int64
	}
	err := db.Group("msg.lobby_id").Scan(&rows).Error
	for _, row := range rows {
		out[row.LobbyID] = row.N
	}
	return out, err
}

// LobbiesByIDs returns the given lobbies, most recently active first.
func (r *Repository) LobbiesByIDs(ctx context.Context, ids []string) ([]Lobby, error) {
	var items []Lobby
	if len(ids) == 0 {
		return items, nil
	}
	err := r.db.WithContext(ctx).Where("id IN ?", ids).Order("last_activity_at DESC, id DESC").Find(&items).Error
	return items, err
}

// MarkRead moves the user's read marker forward to upTo (never back).
func (r *Repository) MarkRead(ctx context.Context, lobbyID, userID, upTo string) error {
	return r.db.WithContext(ctx).Model(&Member{}).
		Where("lobby_id = ? AND user_id = ? AND last_read_id < ?", lobbyID, userID, upTo).
		Update("last_read_id", upTo).Error
}

func (r *Repository) LatestMessageID(ctx context.Context, lobbyID string) (string, error) {
	var ids []string
	err := r.db.WithContext(ctx).Model(&Message{}).Where("lobby_id = ?", lobbyID).
		Order("id DESC").Limit(1).Pluck("id", &ids).Error
	if err != nil || len(ids) == 0 {
		return "", err
	}
	return ids[0], nil
}

// AddMessage stores a message, marks it read for its author and bumps the
// lobby's activity; it must run inside a transaction.
func (r *Repository) AddMessage(ctx context.Context, m *Message) error {
	db := r.db.WithContext(ctx)
	if err := db.Omit("User").Create(m).Error; err != nil {
		return err
	}
	if err := db.Model(&Lobby{}).Where("id = ?", m.LobbyID).
		Updates(map[string]any{"last_activity_at": m.CreatedAt, "updated_at": m.CreatedAt}).Error; err != nil {
		return err
	}
	if err := r.MarkRead(ctx, m.LobbyID, m.UserID, m.ID); err != nil {
		return err
	}
	return db.First(&m.User, "id = ?", m.UserID).Error
}

// Messages returns up to limit messages oldest first, and whether more exist
// beyond them: with after, the ones following it (more = newer exist);
// otherwise the newest ones, before the given id if any (more = older exist).
func (r *Repository) Messages(ctx context.Context, lobbyID, before, after string, limit int) ([]Message, bool, error) {
	db := r.db.WithContext(ctx).Preload("User").Where("lobby_id = ?", lobbyID)
	var items []Message
	if after != "" {
		err := db.Where("id > ?", after).Order("id ASC").Limit(limit + 1).Find(&items).Error
		if err != nil {
			return nil, false, err
		}
		more := len(items) > limit
		if more {
			items = items[:limit]
		}
		return items, more, nil
	}
	if before != "" {
		db = db.Where("id < ?", before)
	}
	if err := db.Order("id DESC").Limit(limit + 1).Find(&items).Error; err != nil {
		return nil, false, err
	}
	more := len(items) > limit
	if more {
		items = items[:limit]
	}
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
	return items, more, nil
}

func (r *Repository) Close(ctx context.Context, l *Lobby) error {
	now := time.Now().UTC()
	res := r.db.WithContext(ctx).Model(&Lobby{}).Where("id = ? AND closed_at IS NULL", l.ID).
		Updates(map[string]any{"closed_at": now, "updated_at": now})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrClosed
	}
	l.ClosedAt = &now
	return nil
}
