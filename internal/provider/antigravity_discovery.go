package provider

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// ProviderID retorna o identificador canônico do adaptador Antigravity CLI.
func (p *AntigravityCLIProvider) ProviderID() string {
	return p.Info().ID
}

// DiscoverModels consulta exclusivamente metadados via `agy models` (zero inferência),
// preservando a saída original sanitizada, a versão observada e o horário da consulta.
func (p *AntigravityCLIProvider) DiscoverModels(ctx context.Context) (ModelDiscoverySnapshot, error) {
	info := p.Info()
	if info.Version == "" || info.Version == "unknown" {
		if pr, err := p.Probe(ctx); err == nil && pr.Info.Version != "" {
			info.Version = pr.Info.Version
		}
	}
	binPath, err := p.ResolveBinary()
	if err != nil {
		return ModelDiscoverySnapshot{}, err
	}

	listCtx, cancel := withBoundedTimeout(ctx, DefaultCLIListTimeout)
	defer cancel()

	safeEnv, _ := BuildSafeEnv(p.hostEnv(), p.cfg.EnvAllowlist)
	sub := runSubprocessSafe(listCtx, binPath, []string{"models"}, safeEnv, "")
	now := p.cfg.Now()
	if sub.Err != nil {
		snap := ModelDiscoverySnapshot{
			SnapshotID:      fmt.Sprintf("models-%s-%d", info.ID, now.UnixNano()),
			ProviderID:      info.ID,
			ProviderVersion: info.Version,
			Method:          "agy models",
			ObservedAt:      now,
			ParseStatus:     "error",
			ParseError:      sanitizeMessage(sub.Stderr),
			RawSanitized:    sanitizeMessage(sub.Stdout),
		}
		return snap, &ProviderError{
			Kind:       classifyProcessErr(listCtx, sub.Err, sub.Stderr),
			ProviderID: info.ID,
			Message:    "failed to discover models via agy models",
			Err:        sub.Err,
		}
	}

	return ParseAntigravityModelsDiscovery(info.ID, info.Version, sub.Stdout, now), nil
}

// ObserveQuota consulta exclusivamente metadados de cota via `agy usage --json` (zero inferência).
func (p *AntigravityCLIProvider) ObserveQuota(ctx context.Context) (QuotaSnapshot, error) {
	info := p.Info()
	if info.Version == "" || info.Version == "unknown" {
		if pr, err := p.Probe(ctx); err == nil && pr.Info.Version != "" {
			info.Version = pr.Info.Version
		}
	}
	binPath, err := p.ResolveBinary()
	if err != nil {
		return QuotaSnapshot{}, err
	}

	qCtx, cancel := withBoundedTimeout(ctx, DefaultCLIListTimeout)
	defer cancel()

	safeEnv, _ := BuildSafeEnv(p.hostEnv(), p.cfg.EnvAllowlist)
	sub := runSubprocessSafe(qCtx, binPath, []string{"usage", "--json"}, safeEnv, "")
	now := p.cfg.Now()
	if sub.Err != nil {
		snap := QuotaSnapshot{
			SnapshotID:      fmt.Sprintf("quota-%s-%d", info.ID, now.UnixNano()),
			ProviderID:      info.ID,
			ProviderVersion: info.Version,
			Method:          "agy usage --json",
			ObservedAt:      now,
			ParseStatus:     "error",
			ParseError:      sanitizeMessage(sub.Stderr),
			RawSanitized:    sanitizeMessage(sub.Stdout),
		}
		return snap, &ProviderError{
			Kind:       classifyProcessErr(qCtx, sub.Err, sub.Stderr),
			ProviderID: info.ID,
			Message:    "failed to observe quota via agy usage --json",
			Err:        sub.Err,
		}
	}

	return ParseAntigravityUsageJSON(info.ID, info.Version, sub.Stdout, now, 15*time.Minute), nil
}

// SimulatedMetadataProvider implementa ModelDiscoverer e QuotaObserver de forma determinística
// para testes e demonstrações sem acesso a rede nem inferências reais.
type SimulatedMetadataProvider struct {
	ID              string
	Version         string
	ModelsSnapshot  ModelDiscoverySnapshot
	QuotaSnap       QuotaSnapshot
	RawModelsOutput string
	RawQuotaOutput  string
	Now             func() time.Time
	QuotaTTL        time.Duration
}

func (s *SimulatedMetadataProvider) ProviderID() string {
	if strings.TrimSpace(s.ID) == "" {
		return "simulated-provider"
	}
	return s.ID
}

func (s *SimulatedMetadataProvider) DiscoverModels(_ context.Context) (ModelDiscoverySnapshot, error) {
	now := time.Now().UTC()
	if s.Now != nil {
		now = s.Now()
	}
	if s.RawModelsOutput != "" {
		return ParseAntigravityModelsDiscovery(s.ProviderID(), s.Version, s.RawModelsOutput, now), nil
	}
	snap := s.ModelsSnapshot
	if snap.ProviderID == "" {
		snap.ProviderID = s.ProviderID()
	}
	if snap.ProviderVersion == "" {
		snap.ProviderVersion = s.Version
	}
	if snap.ObservedAt.IsZero() {
		snap.ObservedAt = now
	}
	if snap.SnapshotID == "" {
		snap.SnapshotID = fmt.Sprintf("models-%s-%d", snap.ProviderID, snap.ObservedAt.UnixNano())
	}
	if snap.ParseStatus == "" {
		snap.ParseStatus = "ok"
	}
	return snap, nil
}

func (s *SimulatedMetadataProvider) ObserveQuota(_ context.Context) (QuotaSnapshot, error) {
	now := time.Now().UTC()
	if s.Now != nil {
		now = s.Now()
	}
	ttl := s.QuotaTTL
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	if s.RawQuotaOutput != "" {
		return ParseAntigravityUsageJSON(s.ProviderID(), s.Version, s.RawQuotaOutput, now, ttl), nil
	}
	snap := s.QuotaSnap
	if snap.ProviderID == "" {
		snap.ProviderID = s.ProviderID()
	}
	if snap.ProviderVersion == "" {
		snap.ProviderVersion = s.Version
	}
	if snap.ObservedAt.IsZero() {
		snap.ObservedAt = now
	}
	if snap.SnapshotID == "" {
		snap.SnapshotID = fmt.Sprintf("quota-%s-%d", snap.ProviderID, snap.ObservedAt.UnixNano())
	}
	if snap.ParseStatus == "" {
		snap.ParseStatus = "ok"
	}
	return snap, nil
}
