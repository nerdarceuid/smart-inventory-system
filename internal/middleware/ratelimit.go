package middleware

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	defaultLoginWindow      = 15 * time.Minute
	defaultLoginMaxFailures = 5

	defaultExportWindow      = 5 * time.Minute
	defaultExportMaxRequests = 5
)

// LoginRateLimiter enforces a Valkey-backed sliding window on failed login attempts.
type LoginRateLimiter struct {
	client      redis.Cmdable
	window      time.Duration
	maxFailures int64
	nowFn       func() time.Time
}

// NewLoginRateLimiter constructs a LoginRateLimiter (5 failed attempts per 15 minutes).
func NewLoginRateLimiter(client redis.Cmdable) *LoginRateLimiter {
	return &LoginRateLimiter{
		client:      client,
		window:      defaultLoginWindow,
		maxFailures: defaultLoginMaxFailures,
		nowFn:       func() time.Time { return time.Now().UTC() },
	}
}

// CheckAllowed verifies whether neither IP nor email has exceeded the failure window.
func (l *LoginRateLimiter) CheckAllowed(ctx context.Context, ip, email string) (bool, time.Duration, error) {
	keys := l.keysFor(ip, email)
	if len(keys) == 0 {
		return true, 0, nil
	}

	now := l.nowFn()
	cutoff := now.Add(-l.window).UnixNano()

	for _, key := range keys {
		pipe := l.client.TxPipeline()
		pipe.ZRemRangeByScore(ctx, key, "-inf", strconv.FormatInt(cutoff, 10))
		cardCmd := pipe.ZCard(ctx, key)
		oldestCmd := pipe.ZRangeWithScores(ctx, key, 0, 0)
		if _, err := pipe.Exec(ctx); err != nil {
			return false, 0, fmt.Errorf("evaluate login rate limit: %w", err)
		}

		if cardCmd.Val() >= l.maxFailures {
			retryAfter := l.window
			if items := oldestCmd.Val(); len(items) > 0 {
				oldestAt := time.Unix(0, int64(items[0].Score)).UTC()
				if rem := oldestAt.Add(l.window).Sub(now); rem > 0 {
					retryAfter = rem
				} else {
					retryAfter = time.Second
				}
			}
			return false, retryAfter, nil
		}
	}

	return true, 0, nil
}

// RecordFailure records a failed login attempt for both IP and email keys.
func (l *LoginRateLimiter) RecordFailure(ctx context.Context, ip, email string) error {
	keys := l.keysFor(ip, email)
	if len(keys) == 0 {
		return nil
	}

	now := l.nowFn()
	score := float64(now.UnixNano())
	cutoff := strconv.FormatInt(now.Add(-l.window).UnixNano(), 10)

	suffixBytes := make([]byte, 8)
	if _, err := rand.Read(suffixBytes); err != nil {
		return fmt.Errorf("generate rate limit member: %w", err)
	}
	member := fmt.Sprintf("%d:%s", now.UnixNano(), hex.EncodeToString(suffixBytes))

	pipe := l.client.TxPipeline()
	for _, key := range keys {
		pipe.ZRemRangeByScore(ctx, key, "-inf", cutoff)
		pipe.ZAdd(ctx, key, redis.Z{Score: score, Member: member})
		pipe.Expire(ctx, key, l.window)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("record failed login attempt: %w", err)
	}
	return nil
}

// Reset clears failure counters for IP and email after successful authentication.
func (l *LoginRateLimiter) Reset(ctx context.Context, ip, email string) error {
	keys := l.keysFor(ip, email)
	if len(keys) == 0 {
		return nil
	}
	if err := l.client.Del(ctx, keys...).Err(); err != nil {
		return fmt.Errorf("reset login rate limit: %w", err)
	}
	return nil
}

func (l *LoginRateLimiter) keysFor(ip, email string) []string {
	var keys []string
	if cleanIP := strings.TrimSpace(ip); cleanIP != "" {
		keys = append(keys, "rl:login:ip:"+cleanIP)
	}
	if cleanEmail := strings.ToLower(strings.TrimSpace(email)); cleanEmail != "" {
		keys = append(keys, "rl:login:email:"+cleanEmail)
	}
	return keys
}

// ClientIP extracts the client IP address, trusting proxy headers only when configured.
func ClientIP(r *http.Request, trustProxyHeaders bool) string {
	if trustProxyHeaders {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			for _, part := range strings.Split(xff, ",") {
				candidate := strings.TrimSpace(part)
				if addr, err := netip.ParseAddr(candidate); err == nil {
					return addr.String()
				}
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			if addr, err := netip.ParseAddr(xri); err == nil {
				return addr.String()
			}
		}
	}

	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

// ExportRateLimiter enforces a Valkey-backed sliding window on heavy report export requests per user.
type ExportRateLimiter struct {
	client      redis.Cmdable
	window      time.Duration
	maxRequests int64
	nowFn       func() time.Time
}

// NewExportRateLimiter constructs an ExportRateLimiter (5 export requests per 5 minutes per user).
func NewExportRateLimiter(client redis.Cmdable) *ExportRateLimiter {
	return &ExportRateLimiter{
		client:      client,
		window:      defaultExportWindow,
		maxRequests: defaultExportMaxRequests,
		nowFn:       func() time.Time { return time.Now().UTC() },
	}
}

// Allow checks whether userID is within the export rate window and records the request when allowed.
func (l *ExportRateLimiter) Allow(ctx context.Context, userID int64) (bool, time.Duration, error) {
	if l == nil || l.client == nil || userID <= 0 {
		return true, 0, nil
	}

	key := fmt.Sprintf("rl:export:user:%d", userID)
	now := l.nowFn()
	cutoff := strconv.FormatInt(now.Add(-l.window).UnixNano(), 10)

	pipe := l.client.TxPipeline()
	pipe.ZRemRangeByScore(ctx, key, "-inf", cutoff)
	cardCmd := pipe.ZCard(ctx, key)
	oldestCmd := pipe.ZRangeWithScores(ctx, key, 0, 0)
	if _, err := pipe.Exec(ctx); err != nil {
		return false, 0, fmt.Errorf("evaluate export rate limit: %w", err)
	}

	if cardCmd.Val() >= l.maxRequests {
		retryAfter := l.window
		if items := oldestCmd.Val(); len(items) > 0 {
			oldestAt := time.Unix(0, int64(items[0].Score)).UTC()
			if rem := oldestAt.Add(l.window).Sub(now); rem > 0 {
				retryAfter = rem
			} else {
				retryAfter = time.Second
			}
		}
		return false, retryAfter, nil
	}

	suffixBytes := make([]byte, 8)
	if _, err := rand.Read(suffixBytes); err != nil {
		return false, 0, fmt.Errorf("generate export rate limit member: %w", err)
	}
	member := fmt.Sprintf("%d:%s", now.UnixNano(), hex.EncodeToString(suffixBytes))

	recordPipe := l.client.TxPipeline()
	recordPipe.ZAdd(ctx, key, redis.Z{Score: float64(now.UnixNano()), Member: member})
	recordPipe.Expire(ctx, key, l.window)
	if _, err := recordPipe.Exec(ctx); err != nil {
		return false, 0, fmt.Errorf("record export rate limit hit: %w", err)
	}
	return true, 0, nil
}
