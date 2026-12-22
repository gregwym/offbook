package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

var (
	ErrAIAdminRequired        = errors.New("only an instance administrator can manage AI settings")
	ErrAIConnectionNotFound   = errors.New("AI connection not found")
	ErrAIConnectionInUse      = errors.New("this connection is still used by a use case")
	ErrAISettingsChanged      = errors.New("AI settings changed; refresh and try again")
	ErrAIModelListUnavailable = errors.New("could not load models for this connection")
	// ErrCategorizationSettings means classification is off or unusable.
	ErrCategorizationSettings = errors.New("choose a connection and a model for categorization in Settings first")
)

// AISettingsInputError explains a rejected value; its text is safe to show.
type AISettingsInputError string

func (e AISettingsInputError) Error() string { return string(e) }

const (
	ErrAIConnectionInvalid AISettingsInputError = "enter a name and a valid HTTP(S) endpoint for the connection"
	ErrAIKeyRequired       AISettingsInputError = "this service needs an API key"
	ErrAIUseCaseInvalid    AISettingsInputError = "unknown AI use case"
	ErrAIEffortInvalid     AISettingsInputError = "a thinking depth is at most 80 characters"
)

// GlobalAIConnectionView is the settings-page view. It contains only the
// hostname, never a URL path or the key.
type GlobalAIConnectionView struct {
	ID       int64    `json:"id"`
	Name     string   `json:"name"`
	Protocol string   `json:"protocol"`
	Host     string   `json:"host"`
	KeySet   bool     `json:"key_set"`
	UsedBy   []string `json:"used_by,omitempty"`
}

type GlobalAIUseCaseView struct {
	Key            string     `json:"key"`
	Enabled        bool       `json:"enabled"`
	ConnectionID   *int64     `json:"connection_id,omitempty"`
	ConnectionName string     `json:"connection_name,omitempty"`
	Protocol       string     `json:"protocol,omitempty"`
	Host           string     `json:"host,omitempty"`
	Model          string     `json:"model"`
	Effort         *string    `json:"effort"`
	ActiveSince    *time.Time `json:"active_since,omitempty"`
}

type GlobalAISettingsView struct {
	CanManage bool `json:"can_manage"`
	// Version identifies the destinations shown. A statement upload sends it
	// back so a file never goes somewhere other than the owner saw.
	Version     string                   `json:"version"`
	Connections []GlobalAIConnectionView `json:"connections,omitempty"`
	UseCases    []GlobalAIUseCaseView    `json:"use_cases"`
}

type CreateAIConnectionInput struct {
	Name     string
	Protocol string
	Endpoint string
	APIKey   string
}

// UpdateAIConnectionInput leaves nil and blank fields alone. The address and
// protocol are the connection's identity and cannot change.
type UpdateAIConnectionInput struct {
	Name   *string
	APIKey *string
}

// SaveAIUseCaseInput turns the use case off when ConnectionID is nil.
type SaveAIUseCaseInput struct {
	ConnectionID *int64
	Model        string
	Effort       *string
}

// ModelCatalogReader asks a connection for its model IDs and thinking depths.
type ModelCatalogReader interface {
	ReadModelCatalog(ctx context.Context, protocol, endpoint, token string) (categorization.ModelCatalog, error)
}

// GlobalAISettingsService owns the instance-wide AI connections and the use
// cases that point at them. It is the only code that decrypts their keys.
type GlobalAISettingsService struct {
	db    *gorm.DB
	repo  repository.GlobalAISettingsRepository
	users repository.UserRepository
	box   *crypto.SecretBox

	catalogReader   ModelCatalogReader
	sampleFactory   SampleCategorizerFactory
	sampleTransport http.RoundTripper
}

func NewGlobalAISettingsService(db *gorm.DB, box *crypto.SecretBox) *GlobalAISettingsService {
	return &GlobalAISettingsService{
		db: db, repo: repository.NewGlobalAISettingsRepository(db),
		users: repository.NewUserRepository(db), box: box,
	}
}

func (s *GlobalAISettingsService) WithModelCatalogReader(r ModelCatalogReader) *GlobalAISettingsService {
	s.catalogReader = r
	return s
}

// IsOpenAIHost reports whether an endpoint is OpenAI itself rather than a
// compatible service.
func IsOpenAIHost(endpoint string) bool {
	u, err := url.Parse(endpoint)
	return err == nil && strings.EqualFold(u.Hostname(), "api.openai.com")
}

// normalizeEndpoint fills in the protocol's usual address and path.
func normalizeEndpoint(protocol, raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		switch protocol {
		case "claude":
			raw = "https://api.anthropic.com"
		case "ollama":
			raw = "http://localhost:11434"
		default:
			raw = "https://api.openai.com"
		}
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return "", ErrAIConnectionInvalid
	}
	switch {
	case protocol == "claude" && u.Path == "":
		return raw + "/v1/messages", nil
	case protocol == "claude" && u.Path == "/v1":
		return raw + "/messages", nil
	case protocol == "openai" && u.Path == "" && IsOpenAIHost(raw):
		return raw + "/v1", nil
	}
	return raw, nil
}

func hostOf(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return u.Host
}

func (s *GlobalAISettingsService) requireAdmin(ctx context.Context, userID int64) error {
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return err
	}
	if !u.IsAdmin {
		return ErrAIAdminRequired
	}
	return nil
}

// aiSnapshot holds both settings tables as they were at one moment.
type aiSnapshot struct {
	conns []model.AIConnection
	uses  []model.AIUseCaseConfig
}

func (s *GlobalAISettingsService) snapshot(ctx context.Context) (*aiSnapshot, error) {
	snap := &aiSnapshot{}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) (err error) {
		repo := repository.NewGlobalAISettingsRepository(tx)
		if snap.conns, err = repo.ListConnections(ctx); err != nil {
			return err
		}
		snap.uses, err = repo.ListUseCases(ctx)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	return snap, nil
}

// version changes whenever a destination, model, depth or key changes.
func (n *aiSnapshot) version() string {
	var fields []any
	for _, c := range n.conns {
		fields = append(fields, c.ID, c.Protocol, c.Endpoint, sha256.Sum256(c.TokenEnc))
	}
	for _, u := range n.uses {
		fields = append(fields, u.Key, u.ConnectionID, u.Model, u.Effort)
	}
	raw, _ := json.Marshal(fields)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

// target returns the saved use case and its connection, both nil when off.
func (n *aiSnapshot) target(key string) (*model.AIUseCaseConfig, *model.AIConnection) {
	for i := range n.uses {
		u := &n.uses[i]
		if u.Key != key || u.ConnectionID == nil {
			continue
		}
		for j := range n.conns {
			if n.conns[j].ID == *u.ConnectionID {
				return u, &n.conns[j]
			}
		}
	}
	return nil, nil
}

func (n *aiSnapshot) usedBy(connID int64) []string {
	var out []string
	for _, key := range model.AIUseCases {
		if _, c := n.target(key); c != nil && c.ID == connID {
			out = append(out, key)
		}
	}
	return out
}

func connectionView(c *model.AIConnection, used []string) *GlobalAIConnectionView {
	return &GlobalAIConnectionView{
		ID: c.ID, Name: c.Name, Protocol: c.Protocol, Host: hostOf(c.Endpoint),
		KeySet: len(c.TokenEnc) > 0, UsedBy: used,
	}
}

// Get returns the settings. Only administrators see connections and use cases
// that are off; everyone sees where the enabled ones send their data.
func (s *GlobalAISettingsService) Get(ctx context.Context, userID int64) (*GlobalAISettingsView, error) {
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	snap, err := s.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	out := &GlobalAISettingsView{CanManage: u.IsAdmin, Version: snap.version(), UseCases: []GlobalAIUseCaseView{}}
	if u.IsAdmin {
		out.Connections = make([]GlobalAIConnectionView, len(snap.conns))
		for i := range snap.conns {
			out.Connections[i] = *connectionView(&snap.conns[i], snap.usedBy(snap.conns[i].ID))
		}
	}
	for _, key := range model.AIUseCases {
		cfg, conn := snap.target(key)
		if cfg == nil {
			if u.IsAdmin {
				out.UseCases = append(out.UseCases, GlobalAIUseCaseView{Key: key})
			}
			continue
		}
		out.UseCases = append(out.UseCases, GlobalAIUseCaseView{
			Key: key, Enabled: true, ConnectionID: cfg.ConnectionID, ConnectionName: conn.Name,
			Protocol: conn.Protocol, Host: hostOf(conn.Endpoint), Model: cfg.Model,
			Effort: cfg.Effort, ActiveSince: cfg.ActiveSince,
		})
	}
	return out, nil
}

func connectionName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || len([]rune(name)) > 120 {
		return "", ErrAIConnectionInvalid
	}
	return name, nil
}

func (s *GlobalAISettingsService) encryptKey(key string) ([]byte, error) {
	enc, err := s.box.Encrypt([]byte(key))
	if err != nil {
		return nil, fmt.Errorf("AI settings: encrypt key: %w", err)
	}
	return enc, nil
}

func (s *GlobalAISettingsService) CreateConnection(ctx context.Context, userID int64, in CreateAIConnectionInput) (*GlobalAIConnectionView, error) {
	if err := s.requireAdmin(ctx, userID); err != nil {
		return nil, err
	}
	name, err := connectionName(in.Name)
	if err != nil {
		return nil, err
	}
	protocol := strings.ToLower(strings.TrimSpace(in.Protocol))
	if protocol == "" {
		protocol = "openai"
	}
	if protocol != "openai" && protocol != "claude" && protocol != "ollama" {
		return nil, ErrAIConnectionInvalid
	}
	c := &model.AIConnection{Name: name, Protocol: protocol}
	if c.Endpoint, err = normalizeEndpoint(protocol, in.Endpoint); err != nil {
		return nil, err
	}
	key := strings.TrimSpace(in.APIKey)
	switch {
	case protocol == "ollama": // Ollama takes no key.
	case key != "":
		if c.TokenEnc, err = s.encryptKey(key); err != nil {
			return nil, err
		}
	case protocol == "claude" || IsOpenAIHost(c.Endpoint):
		return nil, ErrAIKeyRequired
	}
	if err := s.repo.SaveConnection(ctx, c); err != nil {
		return nil, err
	}
	return connectionView(c, nil), nil
}

func (s *GlobalAISettingsService) connection(ctx context.Context, id int64) (*model.AIConnection, error) {
	c, err := s.repo.GetConnection(ctx, id)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrAIConnectionNotFound
	}
	return c, err
}

func (s *GlobalAISettingsService) UpdateConnection(ctx context.Context, userID, id int64, in UpdateAIConnectionInput) (*GlobalAIConnectionView, error) {
	if err := s.requireAdmin(ctx, userID); err != nil {
		return nil, err
	}
	c, err := s.connection(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.Name != nil {
		if c.Name, err = connectionName(*in.Name); err != nil {
			return nil, err
		}
	}
	if key := strings.TrimSpace(value(in.APIKey)); key != "" && c.Protocol != "ollama" {
		if c.TokenEnc, err = s.encryptKey(key); err != nil {
			return nil, err
		}
	}
	if err := s.repo.SaveConnection(ctx, c); err != nil {
		return nil, err
	}
	snap, err := s.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	return connectionView(c, snap.usedBy(id)), nil
}

func (s *GlobalAISettingsService) DeleteConnection(ctx context.Context, userID, id int64) error {
	if err := s.requireAdmin(ctx, userID); err != nil {
		return err
	}
	snap, err := s.snapshot(ctx)
	if err != nil {
		return err
	}
	if used := snap.usedBy(id); len(used) > 0 {
		return fmt.Errorf("%w: %s", ErrAIConnectionInUse, strings.Join(used, ", "))
	}
	err = s.repo.DeleteConnection(ctx, id)
	if errors.Is(err, repository.ErrNotFound) {
		return ErrAIConnectionNotFound
	}
	return err
}

func (s *GlobalAISettingsService) SaveUseCase(ctx context.Context, userID int64, key string, in SaveAIUseCaseInput) (*GlobalAISettingsView, error) {
	if err := s.requireAdmin(ctx, userID); err != nil {
		return nil, err
	}
	if !slices.Contains(model.AIUseCases, key) {
		return nil, ErrAIUseCaseInvalid
	}
	next := &model.AIUseCaseConfig{Key: key}
	if value(in.ConnectionID) != 0 {
		conn, err := s.connection(ctx, *in.ConnectionID)
		if err != nil {
			return nil, err
		}
		next.ConnectionID, next.Model = &conn.ID, strings.TrimSpace(in.Model)
		if effort := strings.TrimSpace(value(in.Effort)); len([]rune(effort)) > 80 {
			return nil, ErrAIEffortInvalid
		} else if effort != "" {
			next.Effort = &effort
		}
		if key == model.AIUseCaseCategorization {
			// Switching the model or connection keeps the start: transactions
			// from before classification was turned on stay untouched.
			next.ActiveSince = new(time.Now().UTC())
			cur, err := s.repo.GetUseCase(ctx, key)
			if err != nil && !errors.Is(err, repository.ErrNotFound) {
				return nil, err
			}
			if cur != nil && cur.ConnectionID != nil && cur.ActiveSince != nil {
				next.ActiveSince = cur.ActiveSince
			}
		}
	}
	if err := s.repo.SaveUseCase(ctx, next); err != nil {
		return nil, err
	}
	return s.Get(ctx, userID)
}

// ModelCatalog lists a connection's models and the thinking depths it reports.
func (s *GlobalAISettingsService) ModelCatalog(ctx context.Context, userID, connectionID int64) (*categorization.ModelCatalog, error) {
	if err := s.requireAdmin(ctx, userID); err != nil {
		return nil, err
	}
	c, err := s.connection(ctx, connectionID)
	if err != nil {
		return nil, err
	}
	token, err := s.decryptKey(c)
	if err != nil || s.catalogReader == nil {
		return nil, ErrAIModelListUnavailable
	}
	catalog, err := s.catalogReader.ReadModelCatalog(ctx, c.Protocol, c.Endpoint, token)
	if err != nil {
		return nil, ErrAIModelListUnavailable
	}
	normalized := categorization.NormalizeModelCatalog(catalog)
	return &normalized, nil
}

func (s *GlobalAISettingsService) decryptKey(c *model.AIConnection) (string, error) {
	if len(c.TokenEnc) == 0 {
		return "", nil
	}
	plain, err := s.box.Decrypt(c.TokenEnc)
	if err != nil {
		return "", errors.New("the stored key of this AI connection could not be read")
	}
	return string(plain), nil
}

func (s *GlobalAISettingsService) resolve(snap *aiSnapshot, key string) (*ResolvedProvider, error) {
	if !slices.Contains(model.AIUseCases, key) {
		return nil, ErrAIUseCaseInvalid
	}
	cfg, conn := snap.target(key)
	if cfg == nil {
		return nil, nil
	}
	token, err := s.decryptKey(conn)
	if err != nil {
		return nil, err
	}
	return &ResolvedProvider{
		Key: key, ConnectionID: conn.ID, Provider: conn.Protocol, Endpoint: conn.Endpoint, Host: hostOf(conn.Endpoint),
		Model: cfg.Model, Effort: value(cfg.Effort), Token: token, Since: cfg.ActiveSince,
	}, nil
}

// Resolve returns where a use case sends its requests, or nil when it is off.
func (s *GlobalAISettingsService) Resolve(ctx context.Context, key string) (*ResolvedProvider, error) {
	snap, err := s.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	return s.resolve(snap, key)
}

// ResolveCategorization is the TargetSource for classification.
func (s *GlobalAISettingsService) ResolveCategorization(ctx context.Context) (*ResolvedProvider, error) {
	return s.Resolve(ctx, model.AIUseCaseCategorization)
}

// ResolveVersion resolves a use case only while the settings are still the
// ones the user saw. It returns ErrAISettingsChanged otherwise.
func (s *GlobalAISettingsService) ResolveVersion(ctx context.Context, key, seen string) (*ResolvedProvider, error) {
	snap, err := s.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	if snap.version() != strings.TrimSpace(seen) {
		return nil, ErrAISettingsChanged
	}
	return s.resolve(snap, key)
}
