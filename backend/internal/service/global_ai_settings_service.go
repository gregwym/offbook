package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

const (
	defaultOpenAIBaseURL = "https://api.openai.com/v1"
	defaultOpenAIModel   = "gpt-4o-mini"
)

var (
	ErrAIAdminRequired        = errors.New("only an instance administrator can manage AI settings")
	ErrAIConnectionInvalid    = errors.New("enter a name and a valid HTTP(S) endpoint for the connection")
	ErrAIConnectionNotFound   = errors.New("AI connection not found")
	ErrAIConnectionInUse      = errors.New("this connection is still used by a use case")
	ErrAIRevisionConflict     = errors.New("AI settings changed; refresh and try again")
	ErrAIKeyNeedsConfirm      = errors.New("replacing this key affects active use cases; confirm the listed impact")
	ErrAIUseCaseInvalid       = errors.New("unknown AI use case")
	ErrAIModelListUnavailable = errors.New("could not load models for this connection")
	ErrAIAdoptionUnavailable  = errors.New("no personal legacy connection is available to adopt")
)

// GlobalAIConnectionView is the safe settings-page view. It contains only the
// hostname, never a URL path, query parameter, or secret.
type GlobalAIConnectionView struct {
	ID       int64    `json:"id"`
	Name     string   `json:"name"`
	Protocol string   `json:"protocol"`
	Host     string   `json:"host"`
	KeySet   bool     `json:"key_set"`
	Revision int64    `json:"revision"`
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
	Efforts        []string   `json:"efforts,omitempty"`
	Revision       int64      `json:"revision"`
	ActiveSince    *time.Time `json:"active_since,omitempty"`
}

// LegacyAdoptionPreview is offered only to an administrator with a usable
// personal legacy connection on an otherwise unconfigured instance. All
// bindings are computed server-side from that row; the client only confirms.
type LegacyAdoptionPreview struct {
	PreviewVersion string                `json:"preview_version"`
	ConnectionName string                `json:"connection_name"`
	Protocol       string                `json:"protocol"`
	Host           string                `json:"host"`
	Model          string                `json:"model,omitempty"`
	UseCases       []GlobalAIUseCaseView `json:"use_cases"`
	BillPayer      bool                  `json:"bill_payer"`
	AutoCategorize bool                  `json:"auto_categorize"`
}

type GlobalAISettingsView struct {
	CanManage   bool                     `json:"can_manage"`
	Version     string                   `json:"version"`
	Connections []GlobalAIConnectionView `json:"connections,omitempty"`
	UseCases    []GlobalAIUseCaseView    `json:"use_cases"`
	Adoption    *LegacyAdoptionPreview   `json:"adoption,omitempty"`
}

type CreateAIConnectionInput struct {
	Name     string
	Protocol string
	Endpoint string
	APIKey   string
}

type UpdateAIConnectionInput struct {
	Name             *string
	APIKey           *string
	ExpectedRevision int64
	ConfirmAffected  bool
}

type SaveAIUseCaseInput struct {
	ConnectionID          *int64
	Model                 string
	Effort                *string
	ExpectedRevision      int64
	ExpectedConfigVersion string
	Confirm               bool
}

type AdoptLegacyInput struct {
	Confirm        bool
	PreviewVersion string
}

// ModelCatalogReader reads model IDs and per-model effort metadata from an
// existing administrator-managed connection using its stored protocol,
// endpoint and decrypted credential. It is injected by the router.
type ModelCatalogReader interface {
	ReadModelCatalog(ctx context.Context, protocol, endpoint, token string) (categorization.ModelCatalog, error)
}

type GlobalAISettingsService struct {
	repo   repository.GlobalAISettingsRepository
	legacy repository.UserSettingsRepository
	users  repository.UserRepository
	box    *crypto.SecretBox
	db     *gorm.DB
	now    func() time.Time

	sampleKit            *ClassificationSampleKit
	samplePrice          func(provider, model string) (categorization.Price, bool)
	sampleBudgetMicroUSD int64
	catalogReader        ModelCatalogReader
}

func NewGlobalAISettingsService(repo repository.GlobalAISettingsRepository, legacy repository.UserSettingsRepository, users repository.UserRepository, box *crypto.SecretBox) *GlobalAISettingsService {
	return &GlobalAISettingsService{repo: repo, legacy: legacy, users: users, box: box, now: func() time.Time { return time.Now().UTC() }}
}

func (s *GlobalAISettingsService) WithDB(db *gorm.DB) *GlobalAISettingsService {
	s.db = db
	return s
}

func (s *GlobalAISettingsService) WithModelCatalogReader(r ModelCatalogReader) *GlobalAISettingsService {
	s.catalogReader = r
	return s
}

func validProtocol(p string) bool {
	return p == "openai" || p == "claude" || p == "ollama"
}

func officialOpenAIEndpoint(endpoint string) bool {
	if strings.TrimSpace(endpoint) == "" {
		return true
	}
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(endpoint), "/"))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), "api.openai.com") && (u.Path == "" || u.Path == "/v1")
}

func defaultEndpoint(protocol string) string {
	switch protocol {
	case "claude":
		return "https://api.anthropic.com/v1/messages"
	case "ollama":
		return "http://localhost:11434"
	default:
		return defaultOpenAIBaseURL
	}
}

func normalizeEndpoint(protocol, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultEndpoint(protocol), nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return "", ErrAIConnectionInvalid
	}
	if u.RawQuery != "" {
		return "", ErrAIConnectionInvalid
	}
	endpoint := strings.TrimRight(raw, "/")
	if protocol == "claude" {
		switch u.Path {
		case "", "/":
			endpoint += "/v1/messages"
		case "/v1":
			endpoint += "/messages"
		}
	}
	if protocol == "openai" && strings.EqualFold(u.Hostname(), "api.openai.com") && (u.Path == "" || u.Path == "/") {
		endpoint += "/v1"
	}
	return endpoint, nil
}

// hostOf returns only the hostname (and non-default port) for display. Paths
// and query parameters are never sent to a browser.
func hostOf(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	if port := u.Port(); port != "" {
		return u.Hostname() + ":" + port
	}
	return u.Hostname()
}

func (s *GlobalAISettingsService) requireAdmin(ctx context.Context, userID int64) (*model.User, error) {
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !u.IsAdmin {
		return nil, ErrAIAdminRequired
	}
	return u, nil
}

func connectionView(c model.AIConnection, used []string) GlobalAIConnectionView {
	return GlobalAIConnectionView{
		ID: c.ID, Name: c.Name, Protocol: c.Protocol, Host: hostOf(c.Endpoint),
		KeySet: len(c.TokenEnc) > 0, Revision: c.Revision, UsedBy: used,
	}
}

func useCaseView(key string, cfg *model.AIUseCaseConfig, conn *model.AIConnection) GlobalAIUseCaseView {
	v := GlobalAIUseCaseView{Key: key, Model: ""}
	if cfg == nil {
		return v
	}
	v.Revision = cfg.Revision
	v.ActiveSince = cfg.ActiveSince
	if cfg.ConnectionID == nil || conn == nil || conn.ID != *cfg.ConnectionID {
		return v
	}
	v.Enabled = true
	v.ConnectionID = cfg.ConnectionID
	v.ConnectionName = conn.Name
	v.Protocol = conn.Protocol
	v.Host = hostOf(conn.Endpoint)
	v.Model = cfg.Model
	v.Effort = cfg.Effort
	return v
}

func versionOf(conns []model.AIConnection, uses []model.AIUseCaseConfig) string {
	type connSig struct {
		ID       int64
		Name     string
		Protocol string
		Endpoint string
		Rev      int64
		Token    string
	}
	type useSig struct {
		Key         string
		Connection  *int64
		Model       string
		Effort      *string
		ActiveSince *time.Time
		License     string
		Rev         int64
	}
	sig := []any{}
	for _, c := range conns {
		tokenHash := sha256.Sum256(c.TokenEnc)
		sig = append(sig, connSig{c.ID, c.Name, c.Protocol, c.Endpoint, c.Revision, hex.EncodeToString(tokenHash[:])})
	}
	for _, u := range uses {
		sig = append(sig, useSig{u.Key, u.ConnectionID, u.Model, u.Effort, u.ActiveSince, u.CategorizationLicense, u.Revision})
	}
	raw, _ := json.Marshal(sig)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

type globalAISnapshot struct {
	conns      []model.AIConnection
	uses       []model.AIUseCaseConfig
	version    string
	configured bool
	legacy     *model.UserSettings
}

// readSnapshot reads the two global tables and their shared version from one
// repeatable-read transaction, so a returned view or resolved provider always
// matches the exact configuration version that was checked.
func (s *GlobalAISettingsService) readSnapshot(ctx context.Context, userID int64, includeLegacy bool) (*globalAISnapshot, error) {
	read := func(gr repository.GlobalAISettingsRepository, lr repository.UserSettingsRepository) (*globalAISnapshot, error) {
		conns, err := gr.ListConnections(ctx)
		if err != nil {
			return nil, err
		}
		uses, err := gr.ListUseCases(ctx)
		if err != nil {
			return nil, err
		}
		snap := &globalAISnapshot{
			conns: conns, uses: uses, version: versionOf(conns, uses),
			configured: len(conns) > 0 || len(uses) > 0,
		}
		if includeLegacy {
			row, err := lr.Get(ctx, userID)
			if err == nil {
				snap.legacy = row
			} else if !errors.Is(err, repository.ErrNotFound) {
				return nil, err
			}
		}
		return snap, nil
	}
	if s.db == nil {
		return read(s.repo, s.legacy)
	}
	var out *globalAISnapshot
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		out, err = read(repository.NewGlobalAISettingsRepository(tx), repository.NewUserSettingsRepository(tx))
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *GlobalAISettingsService) Get(ctx context.Context, userID int64) (*GlobalAISettingsView, error) {
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	snap, err := s.readSnapshot(ctx, userID, u.IsAdmin)
	if err != nil {
		return nil, err
	}
	conns, uses := snap.conns, snap.uses
	connByID := make(map[int64]model.AIConnection, len(conns))
	for _, c := range conns {
		connByID[c.ID] = c
	}
	useByKey := make(map[string]model.AIUseCaseConfig, len(uses))
	refByConn := map[int64][]string{}
	for _, u := range uses {
		useByKey[u.Key] = u
		if u.ConnectionID != nil {
			refByConn[*u.ConnectionID] = append(refByConn[*u.ConnectionID], u.Key)
		}
	}
	out := &GlobalAISettingsView{CanManage: u.IsAdmin, Version: snap.version}
	if u.IsAdmin {
		byID := make(map[int64]GlobalAIConnectionView, len(conns))
		for _, c := range conns {
			cv := connectionView(c, refByConn[c.ID])
			byID[c.ID] = cv
			out.Connections = append(out.Connections, cv)
		}
		if out.Connections == nil {
			out.Connections = []GlobalAIConnectionView{}
		}
		for _, key := range model.AIUseCases {
			var cfg *model.AIUseCaseConfig
			if row, ok := useByKey[key]; ok {
				copy := row
				cfg = &copy
			}
			var conn *model.AIConnection
			if cfg != nil && cfg.ConnectionID != nil {
				if c, ok := connByID[*cfg.ConnectionID]; ok {
					copy := c
					conn = &copy
				}
			}
			out.UseCases = append(out.UseCases, useCaseView(key, cfg, conn))
		}
		if !snap.configured {
			if snap.legacy != nil {
				p, perr := s.previewFromLegacy(snap.legacy, userID)
				if perr != nil {
					return nil, perr
				}
				if p != nil {
					ver, verr := s.adoptionVersion(snap.version, p)
					if verr != nil {
						return nil, verr
					}
					out.Adoption = &LegacyAdoptionPreview{
						PreviewVersion: ver, ConnectionName: p.Name, Protocol: p.Protocol, Host: p.Host,
						Model: p.Model, UseCases: p.UseCases, BillPayer: true, AutoCategorize: p.AutoCategorize,
					}
				}
			}
		}
		return out, nil
	}
	// Non-administrators see only enabled use cases and their real targets.
	// They never receive connection rows, model editing state, or an adoption
	// preview (which would expose another account's connection).
	for _, key := range model.AIUseCases {
		row, ok := useByKey[key]
		if !ok || row.ConnectionID == nil {
			continue
		}
		conn, ok := connByID[*row.ConnectionID]
		if !ok {
			continue
		}
		v := useCaseView(key, &row, &conn)
		if v.Enabled {
			out.UseCases = append(out.UseCases, v)
		}
	}
	if out.UseCases == nil {
		out.UseCases = []GlobalAIUseCaseView{}
	}
	return out, nil
}

func (s *GlobalAISettingsService) CreateConnection(ctx context.Context, userID int64, in CreateAIConnectionInput) (*GlobalAIConnectionView, error) {
	if _, err := s.requireAdmin(ctx, userID); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len([]rune(name)) > 120 {
		return nil, ErrAIConnectionInvalid
	}
	protocol := strings.ToLower(strings.TrimSpace(in.Protocol))
	if protocol == "" {
		protocol = "openai"
	}
	if !validProtocol(protocol) {
		return nil, ErrAIConnectionInvalid
	}
	endpoint, err := normalizeEndpoint(protocol, in.Endpoint)
	if err != nil {
		return nil, err
	}
	key := strings.TrimSpace(in.APIKey)
	if protocol == "claude" && key == "" {
		return nil, errors.New("a Claude connection needs an API key")
	}
	if protocol == "openai" && officialOpenAIEndpoint(endpoint) && key == "" {
		return nil, errors.New("an official OpenAI connection needs an API key")
	}
	if protocol == "ollama" {
		key = ""
	}
	var enc []byte
	if key != "" {
		enc, err = s.box.Encrypt([]byte(key))
		if err != nil {
			return nil, fmt.Errorf("global AI settings: encrypt key: %w", err)
		}
	}
	now := s.now()
	c := &model.AIConnection{Name: name, Protocol: protocol, Endpoint: endpoint, TokenEnc: enc, Revision: 1, CreatedAt: now, UpdatedAt: now}
	if err := s.repo.CreateConnection(ctx, c); err != nil {
		return nil, err
	}
	v := connectionView(*c, nil)
	return &v, nil
}

func (s *GlobalAISettingsService) UpdateConnection(ctx context.Context, userID, id int64, in UpdateAIConnectionInput) (*GlobalAIConnectionView, error) {
	if _, err := s.requireAdmin(ctx, userID); err != nil {
		return nil, err
	}
	cur, err := s.repo.GetConnection(ctx, id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrAIConnectionNotFound
		}
		return nil, err
	}
	name := cur.Name
	if in.Name != nil {
		name = strings.TrimSpace(*in.Name)
		if name == "" || len([]rune(name)) > 120 {
			return nil, ErrAIConnectionInvalid
		}
	}
	var token []byte
	if in.APIKey != nil && strings.TrimSpace(*in.APIKey) != "" {
		if cur.Protocol == "ollama" {
			return nil, ErrAIConnectionInvalid
		}
		refs, err := s.repo.ListUseCases(ctx)
		if err != nil {
			return nil, err
		}
		affected := affectingUseCases(refs, id)
		if len(affected) > 0 && !in.ConfirmAffected {
			return nil, fmt.Errorf("%w: %s", ErrAIKeyNeedsConfirm, strings.Join(affected, ", "))
		}
		token, err = s.box.Encrypt([]byte(strings.TrimSpace(*in.APIKey)))
		if err != nil {
			return nil, fmt.Errorf("global AI settings: encrypt key: %w", err)
		}
	}
	updated, ok, err := s.repo.UpdateConnection(ctx, id, in.ExpectedRevision, name, token, s.now())
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrAIConnectionNotFound
		}
		return nil, err
	}
	if !ok {
		return nil, ErrAIRevisionConflict
	}
	refs, err := s.repo.ListUseCases(ctx)
	if err != nil {
		return nil, err
	}
	v := connectionView(*updated, affectingUseCases(refs, id))
	return &v, nil
}

func affectingUseCases(rows []model.AIUseCaseConfig, connID int64) []string {
	var out []string
	for _, r := range rows {
		if r.ConnectionID != nil && *r.ConnectionID == connID {
			out = append(out, r.Key)
		}
	}
	slices.Sort(out)
	return out
}

func (s *GlobalAISettingsService) DeleteConnection(ctx context.Context, userID, id int64) error {
	if _, err := s.requireAdmin(ctx, userID); err != nil {
		return err
	}
	rows, err := s.repo.ListUseCases(ctx)
	if err != nil {
		return err
	}
	if affected := affectingUseCases(rows, id); len(affected) > 0 {
		return fmt.Errorf("%w: %s", ErrAIConnectionInUse, strings.Join(affected, ", "))
	}
	ok, err := s.repo.DeleteConnection(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrAIConnectionNotFound
	}
	return nil
}

func (s *GlobalAISettingsService) SaveUseCase(ctx context.Context, userID int64, key string, in SaveAIUseCaseInput) (*GlobalAISettingsView, error) {
	if _, err := s.requireAdmin(ctx, userID); err != nil {
		return nil, err
	}
	if !slices.Contains(model.AIUseCases, key) {
		return nil, ErrAIUseCaseInvalid
	}
	var existing *model.AIUseCaseConfig
	cur, err := s.repo.GetUseCase(ctx, key)
	if err == nil {
		existing = cur
	} else if !errors.Is(err, repository.ErrNotFound) {
		return nil, err
	}
	if in.ExpectedConfigVersion != "" {
		snap, err := s.readSnapshot(ctx, 0, false)
		if err != nil {
			return nil, err
		}
		if snap.version != in.ExpectedConfigVersion {
			return nil, ErrAIRevisionConflict
		}
	}
	var expected int64
	if existing != nil {
		expected = existing.Revision
	}
	if in.ExpectedRevision != expected {
		return nil, ErrAIRevisionConflict
	}
	now := s.now()
	next := &model.AIUseCaseConfig{Key: key, UpdatedAt: now, CategorizationLicense: model.AICategorizationLicenseInstance}
	if in.ConnectionID == nil || *in.ConnectionID == 0 {
		// Explicitly off: no active binding, model or depth.
		next.ConnectionID, next.Model, next.Effort, next.ActiveSince = nil, "", nil, nil
	} else {
		conn, err := s.repo.GetConnection(ctx, *in.ConnectionID)
		if err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return nil, ErrAIConnectionNotFound
			}
			return nil, err
		}
		modelID := strings.TrimSpace(in.Model)
		effort := in.Effort
		if effort != nil {
			trimmed := strings.TrimSpace(*effort)
			if trimmed == "" {
				effort = nil
			} else if len([]rune(trimmed)) > 80 {
				return nil, ErrReasoningEffort
			} else {
				effort = &trimmed
				unchanged := existing != nil && existing.ConnectionID != nil &&
					*existing.ConnectionID == conn.ID && existing.Model == modelID &&
					existing.Effort != nil && *existing.Effort == trimmed
				if !unchanged {
					cap, cerr := s.useCaseEffortCapability(ctx, conn, modelID)
					if cerr != nil {
						return nil, cerr
					}
					if !cap.Supports(trimmed) {
						return nil, ErrReasoningEffort
					}
				}
			}
		}
		wasEnabled := existing != nil && existing.ConnectionID != nil
		sameTarget := wasEnabled && *existing.ConnectionID == conn.ID && existing.Model == modelID
		if key == model.AIUseCaseCategorization {
			switch {
			case wasEnabled && sameTarget:
				// A depth or credential change on the same target keeps the
				// existing permission scope: an adopted legacy adoption keeps
				// each member's own historical permission, and an explicit
				// instance-wide enable keeps its original start.
				next.ActiveSince = existing.ActiveSince
				next.CategorizationLicense = existing.CategorizationLicense
				if next.CategorizationLicense == "" {
					next.CategorizationLicense = model.AICategorizationLicenseInstance
				}
			default:
				if !in.Confirm {
					return nil, errors.New("confirm the instance-wide categorization scope before enabling or changing its target")
				}
				t := now
				next.ActiveSince = &t
				next.CategorizationLicense = model.AICategorizationLicenseInstance
			}
		}
		next.ConnectionID, next.Model, next.Effort = &conn.ID, modelID, effort
	}
	if _, ok, err := s.repo.SaveUseCase(ctx, next, expected); err != nil {
		return nil, err
	} else if !ok {
		return nil, ErrAIRevisionConflict
	}
	return s.Get(ctx, userID)
}

// ConnectionForModelList authorizes an administrator and returns the decrypted
// target to the in-process HTTP handler, which asks the selected provider for
// its model IDs. Nothing is sent to any other service.
func (s *GlobalAISettingsService) ConnectionForModelList(ctx context.Context, userID, connectionID int64) (protocol, endpoint, token string, err error) {
	if _, err := s.requireAdmin(ctx, userID); err != nil {
		return "", "", "", err
	}
	c, err := s.repo.GetConnection(ctx, connectionID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return "", "", "", ErrAIConnectionNotFound
		}
		return "", "", "", err
	}
	token, err = decryptConnectionToken(s.box, c)
	if err != nil {
		return "", "", "", ErrAIModelListUnavailable
	}
	return c.Protocol, c.Endpoint, token, nil
}

// ModelCatalog authorizes an administrator, decrypts the stored credential for
// this one connection and returns exact model IDs plus server-owned effort
// capabilities. Handlers never see the credential or provider response body.
func (s *GlobalAISettingsService) ModelCatalog(ctx context.Context, userID, connectionID int64) (*categorization.ModelCatalog, error) {
	protocol, endpoint, token, err := s.ConnectionForModelList(ctx, userID, connectionID)
	if err != nil {
		return nil, err
	}
	if s.catalogReader == nil {
		return nil, ErrAIModelListUnavailable
	}
	catalog, err := s.catalogReader.ReadModelCatalog(ctx, protocol, endpoint, token)
	if err != nil {
		return nil, ErrAIModelListUnavailable
	}
	normalized := categorization.NormalizeModelCatalog(catalog)
	return &normalized, nil
}

// useCaseEffortCapability validates a newly saved explicit effort. OpenAI's
// list API has no effort field, so the documented Chat Completions table is
// authoritative for exact IDs (official endpoint or compatible proxy) and no
// model-list network call is needed here. Claude/Ollama are checked against
// the exact IDs returned by that existing connection's metadata endpoint.
func (s *GlobalAISettingsService) useCaseEffortCapability(ctx context.Context, conn *model.AIConnection, modelID string) (categorization.EffortCapability, error) {
	if conn.Protocol == "openai" {
		return categorization.OpenAIEffortCapability(modelID), nil
	}
	if s.catalogReader == nil {
		return categorization.UnknownEffortCapability(), nil
	}
	token, err := decryptConnectionToken(s.box, conn)
	if err != nil {
		return categorization.UnknownEffortCapability(), ErrAIModelListUnavailable
	}
	catalog, err := s.catalogReader.ReadModelCatalog(ctx, conn.Protocol, conn.Endpoint, token)
	if err != nil {
		return categorization.UnknownEffortCapability(), ErrAIModelListUnavailable
	}
	normalized := categorization.NormalizeModelCatalog(catalog)
	if !normalized.HasModel(modelID) {
		return categorization.UnknownEffortCapability(), nil
	}
	return normalized.Capability(modelID), nil
}

func decryptConnectionToken(box *crypto.SecretBox, c *model.AIConnection) (string, error) {
	if c == nil || len(c.TokenEnc) == 0 {
		return "", nil
	}
	plain, err := box.Decrypt(c.TokenEnc)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// Resolve returns nil, nil when the use case is off. No user settings or
// environment credentials are consulted: the global row is the only source.
func (s *GlobalAISettingsService) Resolve(ctx context.Context, key string) (*ResolvedProvider, error) {
	if !slices.Contains(model.AIUseCases, key) {
		return nil, ErrAIUseCaseInvalid
	}
	snap, err := s.readSnapshot(ctx, 0, false)
	if err != nil {
		return nil, err
	}
	p, _, _, err := s.resolveFromSnapshot(snap, key)
	return p, err
}

func (s *GlobalAISettingsService) resolveFromSnapshot(snap *globalAISnapshot, key string) (*ResolvedProvider, *model.AIUseCaseConfig, *model.AIConnection, error) {
	var cfg *model.AIUseCaseConfig
	for i := range snap.uses {
		if snap.uses[i].Key == key {
			copy := snap.uses[i]
			cfg = &copy
			break
		}
	}
	if cfg == nil || cfg.ConnectionID == nil {
		return nil, cfg, nil, nil
	}
	var conn *model.AIConnection
	for i := range snap.conns {
		if snap.conns[i].ID == *cfg.ConnectionID {
			copy := snap.conns[i]
			conn = &copy
			break
		}
	}
	if conn == nil {
		return nil, cfg, nil, nil
	}
	token, err := decryptConnectionToken(s.box, conn)
	if err != nil {
		return nil, cfg, conn, errors.New("stored connection credentials could not be read")
	}
	out := &ResolvedProvider{
		Key: key, ConnectionID: conn.ID, Provider: conn.Protocol,
		Model: cfg.Model, Endpoint: conn.Endpoint, Token: token,
		Host: hostOf(conn.Endpoint), Since: cfg.ActiveSince, Revision: cfg.Revision,
		ActiveSince: cfg.ActiveSince,
	}
	if cfg.Effort != nil && *cfg.Effort != "" {
		// The stored value was validated when it was saved. Runtime never
		// re-reads capability metadata or filters it through a stale list, so
		// a provider outage or process restart cannot drop a saved choice.
		out.Effort = *cfg.Effort
	}
	return out, cfg, conn, nil
}

// ResolveSnapshot validates the configuration version the user saw and
// resolves the concrete use case, connection and decrypted credential from the
// same repeatable-read snapshot. A version mismatch returns ErrAIRevisionConflict
// together with the current version.
func (s *GlobalAISettingsService) ResolveSnapshot(ctx context.Context, key, expectedVersion string) (*ResolvedProvider, string, error) {
	if !slices.Contains(model.AIUseCases, key) {
		return nil, "", ErrAIUseCaseInvalid
	}
	snap, err := s.readSnapshot(ctx, 0, false)
	if err != nil {
		return nil, "", err
	}
	expectedVersion = strings.TrimSpace(expectedVersion)
	if expectedVersion == "" || expectedVersion != snap.version {
		return nil, snap.version, ErrAIRevisionConflict
	}
	p, _, _, err := s.resolveFromSnapshot(snap, key)
	return p, snap.version, err
}

// ResolveCategorization is the global binding precheck. Runtime categorization
// resolves per user through ResolveCategorizationForUser so adopted legacy
// permissions and starts are checked for the person whose data would be sent.
func (s *GlobalAISettingsService) ResolveCategorization(ctx context.Context) (*ResolvedProvider, error) {
	return s.Resolve(ctx, model.AIUseCaseCategorization)
}

// ResolveCategorizationForUser returns the global model, endpoint, credential
// and depth for uid, combined with that user's effective permission start.
//   - instance: an administrator's explicit instance-wide enable; active_since
//     is the boundary for everyone.
//   - legacy: the administrator adopted their personal connection. Only a
//     member whose own historical row opted in for the same provider, endpoint
//     and model keeps their own effective start. Their model/key are never used.
func (s *GlobalAISettingsService) ResolveCategorizationForUser(ctx context.Context, userID int64) (*ResolvedProvider, error) {
	snap, err := s.readSnapshot(ctx, 0, false)
	if err != nil {
		return nil, err
	}
	p, cfg, conn, err := s.resolveFromSnapshot(snap, model.AIUseCaseCategorization)
	if err != nil || p == nil {
		return p, err
	}
	license := cfg.CategorizationLicense
	if license == "" {
		license = model.AICategorizationLicenseInstance
	}
	if p.Since == nil {
		return nil, nil
	}
	if license != model.AICategorizationLicenseLegacy {
		return p, nil
	}
	row, err := s.legacy.Get(ctx, userID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	since, ok := legacyCategorizationLicense(row, conn, cfg.Model)
	if !ok {
		return nil, nil
	}
	p.Since = &since
	p.ActiveSince = &since
	return p, nil
}

// legacyCategorizationLicense verifies only the historical permission facts:
// the member opted in, and their approved destination (provider, normalized
// endpoint and model) is the same target the global row now uses. It does not
// route, select a model or read a credential.
func legacyCategorizationLicense(row *model.UserSettings, conn *model.AIConnection, modelID string) (time.Time, bool) {
	if row == nil || conn == nil || !row.AutoCategorize || row.CategorizeSince == nil {
		return time.Time{}, false
	}
	if row.PreferredProvider != conn.Protocol {
		return time.Time{}, false
	}
	endpoint, err := normalizeEndpoint(row.PreferredProvider, value(row.APIEndpoint))
	if err != nil || endpoint != conn.Endpoint {
		return time.Time{}, false
	}
	if strings.TrimSpace(value(row.PreferredModel)) != strings.TrimSpace(modelID) {
		return time.Time{}, false
	}
	return row.CategorizeSince.UTC(), true
}

// AdoptLegacy creates the single explicit transfer of the administrator's own
// old connection. It never runs during migration and refuses unless the
// instance still has no global connection/binding.
func (s *GlobalAISettingsService) AdoptLegacy(ctx context.Context, userID int64, in AdoptLegacyInput) (*GlobalAISettingsView, error) {
	if _, err := s.requireAdmin(ctx, userID); err != nil {
		return nil, err
	}
	if !in.Confirm || strings.TrimSpace(in.PreviewVersion) == "" {
		return nil, errors.New("explicit confirmation of the shown destination and use cases is required")
	}
	if s.db == nil {
		return nil, errors.New("adoption requires database transaction wiring")
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Serialize adoption across any administrator account so two
		// confirmations can never both observe an unconfigured instance.
		if err := tx.Exec("SELECT pg_advisory_xact_lock(960001)").Error; err != nil {
			return err
		}
		var user model.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, userID).Error; err != nil {
			return err
		}
		if !user.IsAdmin {
			return ErrAIAdminRequired
		}
		var connCount, useCount int64
		if err := tx.Model(&model.AIConnection{}).Count(&connCount).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.AIUseCaseConfig{}).Count(&useCount).Error; err != nil {
			return err
		}
		if connCount > 0 || useCount > 0 {
			return ErrAIRevisionConflict
		}
		var legacy model.UserSettings
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&legacy, "user_id = ?", userID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAIAdoptionUnavailable
			}
			return err
		}
		p, err := s.previewFromLegacy(&legacy, userID)
		if err != nil {
			return err
		}
		if p == nil {
			return ErrAIAdoptionUnavailable
		}
		ver, err := s.versionTx(ctx, tx)
		if err != nil {
			return err
		}
		want, err := s.adoptionVersion(ver, p)
		if err != nil {
			return err
		}
		if in.PreviewVersion != want {
			return ErrAIRevisionConflict
		}
		now := s.now()
		protocol := legacy.PreferredProvider
		endpoint, err := normalizeEndpoint(protocol, value(legacy.APIEndpoint))
		if err != nil {
			return err
		}
		// Preserve the old ciphertext bytes exactly; no re-encryption or
		// plaintext key ever enters this transaction.
		conn := &model.AIConnection{
			Name: p.Name, Protocol: protocol, Endpoint: endpoint,
			TokenEnc: slices.Clone(legacy.APITokenEnc), Revision: 1, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(conn).Error; err != nil {
			return err
		}
		for _, v := range p.UseCases {
			cfg := model.AIUseCaseConfig{Key: v.Key, Model: v.Model, Effort: v.Effort, Revision: 1, UpdatedAt: now, CategorizationLicense: model.AICategorizationLicenseInstance}
			if v.Enabled {
				id := conn.ID
				cfg.ConnectionID = &id
				cfg.ActiveSince = v.ActiveSince
				if v.Key == model.AIUseCaseCategorization && p.AutoCategorize {
					// Adopting the administrator's own connection does not
					// grant a new instance-wide consent: each member's own
					// verified legacy permission and start stay the boundary.
					cfg.CategorizationLicense = model.AICategorizationLicenseLegacy
				}
			} else {
				cfg.Model = ""
			}
			if err := tx.Create(&cfg).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, userID)
}

func (s *GlobalAISettingsService) versionTx(ctx context.Context, tx *gorm.DB) (string, error) {
	var conns []model.AIConnection
	if err := tx.WithContext(ctx).Order("id").Find(&conns).Error; err != nil {
		return "", err
	}
	var uses []model.AIUseCaseConfig
	if err := tx.WithContext(ctx).Order("key").Find(&uses).Error; err != nil {
		return "", err
	}
	return versionOf(conns, uses), nil
}

type legacyPreviewData struct {
	Name           string
	Protocol       string
	Host           string
	Model          string
	Endpoint       string
	UseCases       []GlobalAIUseCaseView
	AutoCategorize bool
	Fingerprint    string
}

func (s *GlobalAISettingsService) previewFromLegacy(row *model.UserSettings, userID int64) (*legacyPreviewData, error) {
	if row == nil {
		return nil, nil
	}
	protocol := row.PreferredProvider
	if !validProtocol(protocol) {
		return nil, nil
	}
	endpoint, err := normalizeEndpoint(protocol, value(row.APIEndpoint))
	if err != nil {
		return nil, nil
	}
	hasToken := len(row.APITokenEnc) > 0
	if hasToken {
		if s.box == nil {
			return nil, nil
		}
		if _, derr := s.box.Decrypt(row.APITokenEnc); derr != nil {
			// An unreadable legacy credential is not a usable own connection.
			return nil, nil
		}
	}
	switch protocol {
	case "claude":
		if !hasToken {
			return nil, nil
		}
	case "openai":
		if officialOpenAIEndpoint(endpoint) && !hasToken {
			return nil, nil
		}
	}
	p := &legacyPreviewData{
		Name:     fmt.Sprintf("My existing %s connection", protocol),
		Protocol: protocol, Host: hostOf(endpoint), Endpoint: endpoint,
	}
	p.Name = legacyConnectionName(protocol)
	modelID := strings.TrimSpace(value(row.PreferredModel))
	special := protocol == "openai" && officialOpenAIEndpoint(endpoint) && hasToken && modelID == "gpt-6-luna"
	if special {
		p.Model = modelID
		catEnabled := row.AutoCategorize && row.CategorizeSince != nil
		var catEffort *string
		if row.ReasoningEffort != "" && legacySupportsReasoningEffort(protocol, modelID, row.ReasoningEffort) {
			e := row.ReasoningEffort
			catEffort = &e
		}
		var catSince *time.Time
		if catEnabled {
			cp := *row.CategorizeSince
			catSince = &cp
		}
		p.UseCases = []GlobalAIUseCaseView{
			{Key: model.AIUseCaseCategorization, Enabled: catEnabled, Model: modelID, Effort: catEffort, ActiveSince: catSince},
			{Key: model.AIUseCaseStatementExtraction, Enabled: true, Model: modelID},
			{Key: model.AIUseCasePersonalQA, Enabled: true, Model: defaultOpenAIModel},
			{Key: model.AIUseCaseHouseholdQA, Enabled: true, Model: defaultOpenAIModel},
		}
		p.AutoCategorize = catEnabled
	} else {
		for _, key := range model.AIUseCases {
			p.UseCases = append(p.UseCases, GlobalAIUseCaseView{Key: key, Enabled: false, Model: ""})
		}
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d|%s|%s|%s|%s|%v|%v|%v|%x", userID, row.PreferredProvider, value(row.APIEndpoint), modelID, row.ReasoningEffort, row.AutoCategorize, row.CategorizeSince, row.UpdatedAt.UTC().Format(time.RFC3339Nano), row.APITokenEnc)
	p.Fingerprint = hex.EncodeToString(h.Sum(nil))
	return p, nil
}

func legacyConnectionName(protocol string) string {
	switch protocol {
	case "claude":
		return "Existing Claude connection"
	case "ollama":
		return "Existing Ollama connection"
	default:
		return "Existing OpenAI connection"
	}
}

func (s *GlobalAISettingsService) adoptionVersion(configVersion string, p *legacyPreviewData) (string, error) {
	raw, _ := json.Marshal([]any{configVersion, p.Fingerprint})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16]), nil
}

func (s *GlobalAISettingsService) AdoptionPreviewVersionForTest(ctx context.Context, userID int64) (string, error) {
	v, err := s.Get(ctx, userID)
	if err != nil || v.Adoption == nil {
		return "", err
	}
	return v.Adoption.PreviewVersion, nil
}
