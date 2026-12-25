package xunji

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
)

// SetQuotaScope preserves the upstream account's cooldowns across a change
// of the MCP authentication configuration. Set it before serving requests.
func (s *PostgresPreviewStore) SetQuotaScope(value string) error {
	if decoded, err := hex.DecodeString(value); err != nil || len(decoded) != sha256.Size || value != hex.EncodeToString(decoded) {
		return errors.New("XUNJI_QUOTA_SCOPE must be a lowercase SHA-256 hex digest")
	}
	s.quotaScope = value
	return nil
}

func quotaKey(bucket string) string {
	d := sha256.Sum256([]byte(bucket))
	return hex.EncodeToString(d[:])
}

// reserve atomically reserves an upstream-request slot using PostgreSQL's
// clock. Queued requests are bounded just as in the single-replica limiter.
func (s *PostgresPreviewStore) reserve(ctx context.Context, bucket string, interval time.Duration) (time.Duration, error) {
	var seconds float64
	err := s.pool.QueryRow(ctx, `INSERT INTO xunji_upstream_quota(scope,bucket,next_at)
	VALUES($1,$2,clock_timestamp()+make_interval(secs=>$3))
	ON CONFLICT(scope,bucket) DO UPDATE
	SET next_at=greatest(xunji_upstream_quota.next_at,clock_timestamp())+make_interval(secs=>$3)
	WHERE xunji_upstream_quota.next_at<=clock_timestamp()+interval '45 seconds'
	RETURNING extract(epoch FROM (next_at-clock_timestamp()))::double precision-$3`,
		s.quotaScope, quotaKey(bucket), interval.Seconds()).Scan(&seconds)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errors.New("rate limited, wait before retrying")
	}
	if err != nil {
		return 0, errPreviewDB
	}
	return time.Duration(math.Max(0, seconds) * float64(time.Second)), nil
}

func (s *PostgresPreviewStore) deferQuota(ctx context.Context, bucket string, delay time.Duration) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO xunji_upstream_quota(scope,bucket,next_at)
	VALUES($1,$2,clock_timestamp()+make_interval(secs=>$3))
	ON CONFLICT(scope,bucket) DO UPDATE
	SET next_at=greatest(xunji_upstream_quota.next_at,clock_timestamp()+make_interval(secs=>$3))`,
		s.quotaScope, quotaKey(bucket), delay.Seconds())
	if err != nil {
		return errPreviewDB
	}
	return nil
}
