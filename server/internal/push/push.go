// Package push sends Web Push messages for inbox notices (SPEC §11).
package push

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/google/uuid"

	"my-ticket/server/internal/db"
)

// defaultSubject is the VAPID contact claim when MT_VAPID_SUBJECT is unset.
// Push services insist on a mailto: or https: contact, and a real email must
// never be committed.
const defaultSubject = "https://github.com/DevooKim/my-ticket"

const (
	// A day: a phone that is off or asleep still gets the push when it wakes.
	ttlSeconds  = 24 * 60 * 60
	sendTimeout = 10 * time.Second
)

// Config holds the VAPID keys. Without both keys push is off and everything else works.
type Config struct {
	Public  string
	Private string
	Subject string
}

func ConfigFromEnv() Config {
	return Config{
		Public:  strings.TrimSpace(os.Getenv("MT_VAPID_PUBLIC")),
		Private: strings.TrimSpace(os.Getenv("MT_VAPID_PRIVATE")),
		Subject: strings.TrimSpace(os.Getenv("MT_VAPID_SUBJECT")),
	}
}

func (c Config) Enabled() bool { return c.Public != "" && c.Private != "" }

// GenerateKeys makes a VAPID key pair for MT_VAPID_PUBLIC and MT_VAPID_PRIVATE.
func GenerateKeys() (public, private string, err error) {
	private, public, err = webpush.GenerateVAPIDKeys()
	if err != nil {
		return "", "", fmt.Errorf("generate VAPID keys: %w", err)
	}
	return public, private, nil
}

type Service struct {
	conn   *sql.DB
	cfg    Config
	client webpush.HTTPClient
}

// New returns a service that is safe to use even when push is off.
// client may be nil.
func New(conn *sql.DB, cfg Config, client *http.Client) *Service {
	if client == nil {
		client = &http.Client{Timeout: sendTimeout}
	}
	if cfg.Subject == "" {
		cfg.Subject = defaultSubject
	}
	return &Service{conn: conn, cfg: cfg, client: client}
}

func (s *Service) Enabled() bool { return s != nil && s.cfg.Enabled() }

// PublicKey is the application server key the browser subscribes with.
func (s *Service) PublicKey() string {
	if !s.Enabled() {
		return ""
	}
	return s.cfg.Public
}

// Subscription is what the browser's PushSubscription holds. It stays on the
// server: no response and no synced table carries it.
type Subscription struct {
	Endpoint string
	P256dh   string
	Auth     string
}

// ErrInvalid marks a subscription the browser could not have produced.
var ErrInvalid = errors.New("invalid push subscription")

func hash(endpoint string) []byte {
	sum := sha256.Sum256([]byte(endpoint))
	return sum[:]
}

func (sub Subscription) validate() error {
	u, err := url.Parse(sub.Endpoint)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || sub.P256dh == "" || sub.Auth == "" {
		return ErrInvalid
	}
	return nil
}

// Save stores an account's subscription, or refreshes its keys when the
// account already has the endpoint. A browser signed in to several accounts
// keeps one row per account (SPEC §6.1).
func (s *Service) Save(ctx context.Context, account string, sub Subscription) error {
	if err := sub.validate(); err != nil {
		return err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("generate subscription ID: %w", err)
	}
	err = db.New(s.conn).UpsertPushSubscription(ctx, db.UpsertPushSubscriptionParams{
		ID: id.String(), Hash: hash(sub.Endpoint), Endpoint: sub.Endpoint, P256dh: sub.P256dh, Auth: sub.Auth,
		CreatedAt: time.Now().UTC().Format(db.TimestampLayout), AccountID: account,
	})
	if err != nil {
		return fmt.Errorf("save push subscription: %w", err)
	}
	return nil
}

// IsPerson reports whether an actor is a person. Only a person's devices may
// subscribe: a bot must not be able to point notifications somewhere else.
func (s *Service) IsPerson(ctx context.Context, actor string) (bool, error) {
	var kind string
	err := s.conn.QueryRowContext(ctx, `SELECT kind FROM actors WHERE id = ? AND deleted_at IS NULL`, actor).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read actor kind: %w", err)
	}
	return kind == "human", nil
}

// Has reports whether this endpoint is subscribed. The endpoint is a
// capability URL, so callers send it in a body, never in a URL.
func (s *Service) Has(ctx context.Context, account, endpoint string) (bool, error) {
	var one int
	err := s.conn.QueryRowContext(ctx, `SELECT 1 FROM push_subscriptions WHERE account_id = ? AND hash = ?`, account, hash(endpoint)).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read push subscription: %w", err)
	}
	return true, nil
}

// Remove drops the account's subscription of the endpoint; other accounts on
// the same browser keep theirs.
func (s *Service) Remove(ctx context.Context, account, endpoint string) error {
	if err := db.New(s.conn).DeletePushSubscription(ctx, db.DeletePushSubscriptionParams{AccountID: account, Hash: hash(endpoint)}); err != nil {
		return fmt.Errorf("delete push subscription: %w", err)
	}
	return nil
}

// KindOn reports whether an account switched a notice kind on. Unset means on.
func (s *Service) KindOn(ctx context.Context, account, kind string) (bool, error) {
	var value string
	err := s.conn.QueryRowContext(ctx, `SELECT value FROM settings WHERE account_id = ? AND key = ? AND deleted_at IS NULL`,
		account, "push_"+kind).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read push setting: %w", err)
	}
	var on bool
	if json.Unmarshal([]byte(value), &on) != nil {
		return true, nil
	}
	return on, nil
}

// Notice is the part of an inbox notice a push needs.
type Notice struct {
	ID      string
	Kind    string
	IssueID string
	RunID   string
	// Body is the one-line summary; empty falls back to the run's own text.
	Body string
	// Account is whose inbox the notice is in; empty means the issue's
	// reviewer when that is a person.
	Account   string
	ActorID   string
	ProjectID string
}

// Payload is the JSON the service worker receives.
type Payload struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	// URL is the in-app path the notification opens.
	URL string `json:"url"`
	Tag string `json:"tag"`
	// Count is the number of open notices, for the app icon badge.
	Count       int    `json:"count"`
	Account     string `json:"account"`
	AccountName string `json:"account_name"`
}

func kindLabel(kind string) (string, bool) {
	switch kind {
	case "review":
		return "리뷰 요청", true
	case "question":
		return "질문", true
	case "failed":
		return "실패", true
	case "assigned":
		return "할당됨", true
	case "mention":
		return "멘션", true
	case "added":
		return "프로젝트에 추가됨", true
	case "canceled":
		return "실행 취소됨", true
	}
	return "", false
}

func isPersonNotice(kind string) bool {
	return kind == "assigned" || kind == "mention" || kind == "added" || kind == "canceled"
}

func (s *Service) actorName(ctx context.Context, id string) string {
	if id == "" {
		return ""
	}
	var name string
	if err := s.conn.QueryRowContext(ctx, `SELECT name FROM actors WHERE id = ?`, id).Scan(&name); err != nil {
		return ""
	}
	return name
}

// Notify pushes one notice to the devices of the account whose inbox it is
// in (SPEC §11). It sends nothing when push is off, that account switched the
// kind off, or a bot reviews the issue (an orchestrator's sub-issues are not
// news for the person).
func (s *Service) Notify(ctx context.Context, n Notice) error {
	if !s.Enabled() {
		return nil
	}
	label, ok := kindLabel(n.Kind)
	if !ok {
		return fmt.Errorf("unknown notice kind %q", n.Kind)
	}
	var account, heading, body, path string
	if n.Kind == "added" {
		account = n.Account
		if account == "" {
			return nil
		}
		var projectName string
		err := s.conn.QueryRowContext(ctx, `SELECT name FROM projects WHERE id = ? AND deleted_at IS NULL`, n.ProjectID).Scan(&projectName)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read notice project: %w", err)
		}
		heading = label
		actor := s.actorName(ctx, n.ActorID)
		line := "프로젝트에 추가"
		if actor != "" {
			line = actor + " 님이 프로젝트에 추가"
		}
		body = projectName + "\n" + line
		path = "/projects/" + url.PathEscape(n.ProjectID)
	} else {
		var title, key, reviewer, reviewerKind string
		var number sql.NullInt64
		err := s.conn.QueryRowContext(ctx, `SELECT i.title, i.number, p.key, i.reviewer_id, COALESCE(a.kind, '') FROM issues i
			JOIN projects p ON p.id = i.project_id LEFT JOIN actors a ON a.id = i.reviewer_id WHERE i.id = ? AND i.deleted_at IS NULL AND p.deleted_at IS NULL`, n.IssueID).
			Scan(&title, &number, &key, &reviewer, &reviewerKind)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read notice issue: %w", err)
		}
		if !isPersonNotice(n.Kind) && reviewerKind != "human" {
			return nil
		}
		account = n.Account
		if account == "" {
			account = reviewer
		}
		// Same address the app's own links use; an issue without a number is addressed by id.
		ref := n.IssueID
		name := ""
		if number.Valid {
			ref = fmt.Sprintf("%s-%d", key, number.Int64)
			name = ref
		}
		heading = label
		if name != "" {
			heading += " · " + name
		}
		var summary string
		switch n.Kind {
		case "assigned":
			if actor := s.actorName(ctx, n.ActorID); actor != "" {
				summary = actor + " 님이 나에게 할당"
			} else {
				summary = "나에게 할당"
			}
		case "mention":
			text := oneLine(n.Body)
			if actor := s.actorName(ctx, n.ActorID); actor != "" && text != "" {
				summary = actor + ": " + text
			} else {
				summary = text
			}
		case "canceled":
			actor := s.actorName(ctx, n.ActorID)
			bot := oneLine(n.Body)
			if bot == "" && n.RunID != "" {
				var name sql.NullString
				if err := s.conn.QueryRowContext(ctx, `SELECT a.name FROM runs r JOIN actors a ON a.id = r.bot_id WHERE r.id = ?`, n.RunID).Scan(&name); err == nil {
					bot = oneLine(name.String)
				}
			}
			switch {
			case actor != "" && bot != "":
				summary = actor + " 님이 " + bot + "의 실행을 취소"
			case actor != "":
				summary = actor + " 님이 실행을 취소"
			case bot != "":
				summary = bot + "의 실행이 취소됨"
			default:
				summary = "실행이 취소됨"
			}
		default:
			summary = oneLine(n.Body)
			if summary == "" {
				summary = s.runText(ctx, n)
			}
		}
		body = title
		if summary != "" {
			body += "\n" + summary
		}
		path = "/issue/" + url.PathEscape(ref)
	}
	on, err := s.KindOn(ctx, account, n.Kind)
	if err != nil || !on {
		return err
	}
	var count int
	var accountName string
	err = s.conn.QueryRowContext(ctx, `SELECT a.name, (SELECT COUNT(*) FROM notices n
		LEFT JOIN issues i ON i.id = n.issue_id AND i.deleted_at IS NULL
		LEFT JOIN projects p ON p.id = COALESCE(i.project_id, n.project_id) AND p.deleted_at IS NULL
		WHERE n.account_id = a.id AND n.resolved_at IS NULL AND n.deleted_at IS NULL
		AND p.id IS NOT NULL AND (n.type = 'added' OR i.id IS NOT NULL))
		FROM accounts acc JOIN actors a ON a.id = acc.actor_id WHERE a.id = ? AND a.deleted_at IS NULL AND acc.disabled_at IS NULL`, account).Scan(&accountName, &count)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read push account and count: %w", err)
	}
	message, err := json.Marshal(Payload{Title: heading, Body: body, URL: path, Tag: "notice-" + n.ID, Count: count,
		Account: account, AccountName: accountName})
	if err != nil {
		return fmt.Errorf("encode push payload: %w", err)
	}
	return s.send(ctx, account, message)
}

// runText is the fallback summary: what the run reported, or why it failed.
func (s *Service) runText(ctx context.Context, n Notice) string {
	if n.RunID == "" {
		return ""
	}
	column := "summary"
	if n.Kind == "failed" {
		column = "error"
	}
	var text sql.NullString
	if err := s.conn.QueryRowContext(ctx, `SELECT `+column+` FROM runs WHERE id = ?`, n.RunID).Scan(&text); err != nil {
		return ""
	}
	return oneLine(text.String)
}

func oneLine(text string) string {
	text = strings.TrimSpace(text)
	if i := strings.IndexAny(text, "\r\n"); i >= 0 {
		text = strings.TrimSpace(text[:i])
	}
	if runes := []rune(text); len(runes) > 120 {
		text = string(runes[:119]) + "…"
	}
	return text
}

func (s *Service) send(ctx context.Context, account string, message []byte) error {
	subs, err := db.New(s.conn).ListPushSubscriptions(ctx, account)
	if err != nil {
		return fmt.Errorf("list push subscriptions: %w", err)
	}
	var wg sync.WaitGroup
	for _, sub := range subs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// The library appends padding into the message's spare capacity, so each send needs its own copy.
			s.sendOne(ctx, sub, slices.Clone(message))
		}()
	}
	wg.Wait()
	return nil
}

// sendOne never returns an error: one dead device must not stop the others.
// Only the status is logged because the endpoint is a secret URL.
func (s *Service) sendOne(ctx context.Context, sub db.PushSubscription, message []byte) {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	response, err := webpush.SendNotificationWithContext(ctx, message, &webpush.Subscription{
		Endpoint: sub.Endpoint, Keys: webpush.Keys{Auth: sub.Auth, P256dh: sub.P256dh},
	}, &webpush.Options{
		HTTPClient: s.client, Subscriber: s.cfg.Subject, VAPIDPublicKey: s.cfg.Public, VAPIDPrivateKey: s.cfg.Private,
		TTL: ttlSeconds, Urgency: webpush.UrgencyHigh,
	})
	if err != nil {
		// A transport error quotes the whole request URL, which is the secret endpoint.
		if urlErr, ok := errors.AsType[*url.Error](err); ok {
			err = urlErr.Err
		}
		slog.Warn("push send failed", "subscription", sub.ID, "error", err)
		return
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	switch {
	case response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone:
		// The browser dropped the subscription; it will never work again.
		if err := db.New(s.conn).DeleteExpiredPushSubscription(context.WithoutCancel(ctx), sub.Hash); err != nil {
			slog.Warn("delete expired push subscription failed", "subscription", sub.ID, "error", err)
		}
	case response.StatusCode >= 300:
		slog.Warn("push rejected", "subscription", sub.ID, "status", response.StatusCode)
	default:
		slog.Info("push sent", "subscription", sub.ID, "status", response.StatusCode)
	}
}
