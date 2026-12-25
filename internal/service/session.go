package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

const sessionTokenBytes = 32

// Session represents an active authenticated user session stored in Valkey.
type Session struct {
	IDHash     string          `json:"id_hash"`
	UserID     int64           `json:"user_id"`
	Email      string          `json:"email"`
	Role       store.UsersRole `json:"role"`
	CreatedAt  time.Time       `json:"created_at"`
	LastSeenAt time.Time       `json:"last_seen_at"`
}

// SessionManager manages opaque session lifecycle in Valkey.
type SessionManager interface {
	Create(ctx context.Context, userID int64, email string, role store.UsersRole) (string, error)
	Get(ctx context.Context, rawToken string) (Session, error)
	GetAndTouch(ctx context.Context, rawToken string) (Session, error)
	Delete(ctx context.Context, rawToken string) error
	RevokeUserSessions(ctx context.Context, userID int64) error
}

// ValkeySessionStore stores hashed-key opaque sessions in Valkey with idle and absolute TTLs.
type ValkeySessionStore struct {
	client  redis.Cmdable
	idleTTL time.Duration
	maxTTL  time.Duration
	nowFn   func() time.Time
}

// NewValkeySessionStore constructs a ValkeySessionStore.
func NewValkeySessionStore(client redis.Cmdable, idleTTL, maxTTL time.Duration) *ValkeySessionStore {
	return &ValkeySessionStore{
		client:  client,
		idleTTL: idleTTL,
		maxTTL:  maxTTL,
		nowFn:   func() time.Time { return time.Now().UTC() },
	}
}

// Create generates a 32-byte crypto/rand opaque session token and persists its metadata in Valkey.
func (s *ValkeySessionStore) Create(ctx context.Context, userID int64, email string, role store.UsersRole) (string, error) {
	rawBytes := make([]byte, sessionTokenBytes)
	if _, err := rand.Read(rawBytes); err != nil {
		return "", fmt.Errorf("generate session token: %w", err)
	}
	rawToken := base64.RawURLEncoding.EncodeToString(rawBytes)
	idHash := hashSessionToken(rawToken)
	now := s.nowFn()

	sess := Session{
		IDHash:     idHash,
		UserID:     userID,
		Email:      email,
		Role:       role,
		CreatedAt:  now,
		LastSeenAt: now,
	}
	payload, err := json.Marshal(sess)
	if err != nil {
		return "", fmt.Errorf("marshal session: %w", err)
	}

	ttl := min(s.idleTTL, s.maxTTL)
	pipe := s.client.TxPipeline()
	pipe.Set(ctx, sessionKey(idHash), payload, ttl)
	pipe.SAdd(ctx, userSessionsKey(userID), idHash)
	pipe.Expire(ctx, userSessionsKey(userID), s.maxTTL)
	if _, err := pipe.Exec(ctx); err != nil {
		return "", fmt.Errorf("persist session in valkey: %w", err)
	}

	return rawToken, nil
}

// Get loads a session and enforces absolute max lifetime without refreshing the idle TTL.
func (s *ValkeySessionStore) Get(ctx context.Context, rawToken string) (Session, error) {
	sess, _, err := s.loadSession(ctx, rawToken)
	return sess, err
}

// GetAndTouch loads a session, enforces absolute max lifetime, and refreshes the sliding idle TTL.
func (s *ValkeySessionStore) GetAndTouch(ctx context.Context, rawToken string) (Session, error) {
	sess, remainingMax, err := s.loadSession(ctx, rawToken)
	if err != nil {
		return Session{}, err
	}

	sess.LastSeenAt = s.nowFn()
	updated, err := json.Marshal(sess)
	if err != nil {
		return Session{}, fmt.Errorf("marshal touched session: %w", err)
	}

	nextTTL := min(s.idleTTL, remainingMax)
	if err := s.client.Set(ctx, sessionKey(sess.IDHash), updated, nextTTL).Err(); err != nil {
		return Session{}, fmt.Errorf("refresh session ttl: %w", err)
	}

	return sess, nil
}

func (s *ValkeySessionStore) loadSession(ctx context.Context, rawToken string) (Session, time.Duration, error) {
	if rawToken == "" {
		return Session{}, 0, ErrUnauthorized
	}

	idHash := hashSessionToken(rawToken)
	key := sessionKey(idHash)
	raw, err := s.client.Get(ctx, key).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return Session{}, 0, ErrUnauthorized
		}
		return Session{}, 0, fmt.Errorf("read session from valkey: %w", err)
	}

	var sess Session
	if err := json.Unmarshal(raw, &sess); err != nil {
		return Session{}, 0, fmt.Errorf("decode session: %w", err)
	}

	now := s.nowFn()
	remainingMax := s.maxTTL - now.Sub(sess.CreatedAt)
	if remainingMax <= 0 {
		if delErr := s.deleteByHash(ctx, sess.UserID, idHash); delErr != nil {
			return Session{}, 0, fmt.Errorf("cleanup expired session: %w", delErr)
		}
		return Session{}, 0, ErrUnauthorized
	}

	return sess, remainingMax, nil
}

// Delete removes a single session from Valkey.
func (s *ValkeySessionStore) Delete(ctx context.Context, rawToken string) error {
	if rawToken == "" {
		return nil
	}
	idHash := hashSessionToken(rawToken)
	key := sessionKey(idHash)

	var userID int64
	if raw, err := s.client.Get(ctx, key).Bytes(); err == nil {
		var sess Session
		if unmarshalErr := json.Unmarshal(raw, &sess); unmarshalErr == nil {
			userID = sess.UserID
		}
	}
	return s.deleteByHash(ctx, userID, idHash)
}

// RevokeUserSessions deletes every active session associated with userID.
func (s *ValkeySessionStore) RevokeUserSessions(ctx context.Context, userID int64) error {
	setKey := userSessionsKey(userID)
	hashes, err := s.client.SMembers(ctx, setKey).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return fmt.Errorf("list user sessions for %d: %w", userID, err)
	}

	pipe := s.client.TxPipeline()
	for _, h := range hashes {
		pipe.Del(ctx, sessionKey(h))
	}
	pipe.Del(ctx, setKey)
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("revoke sessions for user %d: %w", userID, err)
	}
	return nil
}

func (s *ValkeySessionStore) deleteByHash(ctx context.Context, userID int64, idHash string) error {
	pipe := s.client.TxPipeline()
	pipe.Del(ctx, sessionKey(idHash))
	if userID > 0 {
		pipe.SRem(ctx, userSessionsKey(userID), idHash)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("delete session key: %w", err)
	}
	return nil
}

func hashSessionToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

func sessionKey(idHash string) string {
	return "session:" + idHash
}

func userSessionsKey(userID int64) string {
	return fmt.Sprintf("user_sessions:%d", userID)
}
