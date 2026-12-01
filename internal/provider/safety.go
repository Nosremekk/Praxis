package provider

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"
	"time"
)

// FinancialAuthority emite e verifica atestações financeiras vinculadas à instância
// ativa do supervisor usando HMAC-SHA256 com chave secreta efêmera em memória.
// Isso impede que código externo ou construtores exportados fabriquem evidências
// aceitas por esta autoridade.
type FinancialAuthority struct {
	secret []byte
}

// NewFinancialAuthority cria uma autoridade emissora com chave secreta aleatória de 32 bytes.
func NewFinancialAuthority() (*FinancialAuthority, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate financial authority key: %w", err)
	}
	return &FinancialAuthority{secret: key}, nil
}

// Issue emite um FinancialStatus assinado por esta autoridade para fontes confiáveis.
func (a *FinancialAuthority) Issue(source FinancialEvidenceSource, scope, evidence string, now time.Time, ttl time.Duration) (FinancialStatus, error) {
	st, err := IssueVerifiedFinancialStatus(source, scope, evidence, now, ttl)
	if err != nil {
		return FinancialStatus{}, err
	}
	st.hmacTag = a.sign(st)
	return st, nil
}

// Verify valida tanto as regras determinísticas de CheckFinancialSafety quanto a
// assinatura HMAC emitida por esta autoridade específica (rejeitando status criados
// por construtores exportados fora desta autoridade).
func (a *FinancialAuthority) Verify(providerID string, transport TransportKind, status FinancialStatus, now time.Time) error {
	if err := CheckFinancialSafety(providerID, transport, status, now); err != nil {
		return err
	}
	if transport == TransportSimulated && status.Source == EvidenceSourceSimulated {
		return nil
	}
	if a == nil || len(a.secret) == 0 || len(status.hmacTag) == 0 {
		return &ProviderError{
			Kind:       ErrKindFinancialBlocked,
			ProviderID: providerID,
			Message:    "execution blocked fail-closed: financial evidence lacks supervisor authority signature",
		}
	}
	expected := a.sign(status)
	if !hmac.Equal(status.hmacTag, expected) {
		return &ProviderError{
			Kind:       ErrKindFinancialBlocked,
			ProviderID: providerID,
			Message:    "execution blocked fail-closed: financial evidence signature mismatch or tampered fields",
		}
	}
	return nil
}

func (a *FinancialAuthority) sign(st FinancialStatus) []byte {
	mac := hmac.New(sha256.New, a.secret)
	payload := fmt.Sprintf("%s|%s|%s|%s|%d|%d",
		st.State, st.Source, st.Scope, st.Evidence,
		st.VerifiedAt.UTC().UnixNano(), st.ExpiresAt.UTC().UnixNano(),
	)
	_, _ = mac.Write([]byte(payload))
	return mac.Sum(nil)
}

// DefaultEnvAllowlist define o conjunto mínimo conservador de variáveis de ambiente
// repassáveis a subprocessos de agentes.
//
// Ressalva obrigatória: construir o ambiente a partir desta allowlist reduz vazamento
// acidental de chaves em variáveis de ambiente, mas NÃO comprova isoladamente ausência
// de cobrança adicional (arquivos locais de configuração ou perfil ativo no provedor
// ainda podem incorrer em faturamento).
var DefaultEnvAllowlist = []string{
	"HOME",
	"LANG",
	"LC_ALL",
	"LC_CTYPE",
	"LOGNAME",
	"PATH",
	"TERM",
	"TMPDIR",
	"USER",
	"XDG_CACHE_HOME",
	"XDG_CONFIG_HOME",
	"XDG_DATA_HOME",
	"XDG_RUNTIME_DIR",
}

// blockedEnvExact contém nomes de variáveis de credenciais de API e nuvem que são
// sempre rejeitadas, mesmo que eventualmente informadas em uma allowlist customizada.
var blockedEnvExact = map[string]struct{}{
	"ANTHROPIC_API_KEY":              {},
	"AWS_ACCESS_KEY_ID":              {},
	"AWS_SECRET_ACCESS_KEY":          {},
	"AWS_SESSION_TOKEN":              {},
	"AZURE_OPENAI_API_KEY":           {},
	"CLOUDSDK_AUTH_ACCESS_TOKEN":     {},
	"GEMINI_API_KEY":                 {},
	"GOOGLE_API_KEY":                 {},
	"GOOGLE_APPLICATION_CREDENTIALS": {},
	"GOOGLE_CLOUD_PROJECT":           {},
	"GOOGLE_CLOUD_QUOTA_PROJECT":     {},
	"HF_TOKEN":                       {},
	"HUGGINGFACE_HUB_TOKEN":          {},
	"OPENAI_API_KEY":                 {},
	"OPENAI_ORG_ID":                  {},
	"VERTEX_API_KEY":                 {},
	"VERTEX_PROJECT":                 {},
}

var blockedEnvPrefixes = []string{
	"AWS_",
	"AZURE_",
	"CLOUDSDK_",
	"GCP_",
	"GOOGLE_CLOUD_",
	"VERTEX_",
}

var blockedEnvSubstrings = []string{
	"_API_KEY",
	"_SECRET_KEY",
	"_ACCESS_KEY",
	"_AUTH_TOKEN",
	"_PRIVATE_KEY",
	"OAUTH_TOKEN",
	"REFRESH_TOKEN",
	"CREDENTIALS",
}

// forbiddenFlags reúne flags que desativam barreiras obrigatórias de segurança ou
// introduzem credenciais/endpoints faturáveis diretamente por linha de comando.
var forbiddenFlags = map[string]struct{}{
	"dangerously-skip-permissions": {},
	"skip-permissions":             {},
	"no-sandbox":                   {},
	"disable-sandbox":              {},
	"bypass-sandbox":               {},
	"yolo":                         {},
	"allow-all-tools":              {},
	"auto-approve-all":             {},
	"api-key":                      {},
	"gemini-api-key":               {},
	"openai-api-key":               {},
	"cloud-code-endpoint":          {},
	"cloud_code_endpoint":          {},
	"use-stubby-auth":              {},
	"use_stubby_auth":              {},
}

// EnvSanitizationReport registra apenas nomes de variáveis (nunca valores) para auditoria.
type EnvSanitizationReport struct {
	AllowedKeys               []string
	BlockedKeys               []string
	DroppedKeys               []string
	ProvesFinancialSafetyOnly bool
}

// NewSimulatedFinancialStatus emite um status financeiro atestado EXCLUSIVAMENTE
// para o transporte simulado local. Nunca pode autorizar transporte real (ACP/CLI).
func NewSimulatedFinancialStatus(scope, evidence string, now time.Time, ttl time.Duration) FinancialStatus {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if ttl <= 0 {
		ttl = time.Hour
	}
	return FinancialStatus{
		State:      FinancialSafeVerified,
		Source:     EvidenceSourceSimulated,
		Scope:      scope,
		Evidence:   evidence,
		VerifiedAt: now,
		ExpiresAt:  now.Add(ttl),
		attested:   true,
	}
}

// IssueVerifiedFinancialStatus emite um status financeiro atestado pelo núcleo confiável
// do orquestrador a partir de uma fonte de política local ou verificação oficial do provedor.
func IssueVerifiedFinancialStatus(source FinancialEvidenceSource, scope, evidence string, now time.Time, ttl time.Duration) (FinancialStatus, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if source != EvidenceSourceHostPolicy && source != EvidenceSourceProviderOfficial {
		return FinancialStatus{}, &ProviderError{
			Kind:    ErrKindFinancialBlocked,
			Message: fmt.Sprintf("cannot issue verified financial status from untrusted source %q", source),
		}
	}
	if strings.TrimSpace(scope) == "" || strings.TrimSpace(evidence) == "" || ttl <= 0 {
		return FinancialStatus{}, &ProviderError{
			Kind:    ErrKindFinancialBlocked,
			Message: "verified financial status requires non-empty scope, evidence, and positive ttl",
		}
	}
	return FinancialStatus{
		State:      FinancialSafeVerified,
		Source:     source,
		Scope:      scope,
		Evidence:   evidence,
		VerifiedAt: now,
		ExpiresAt:  now.Add(ttl),
		attested:   true,
	}, nil
}

// CheckFinancialSafety aplica a trava fail-closed obrigatória antes de qualquer inferência.
//
// Regras determinísticas:
//   - Exige atestação interna (attested == true), impedindo fabricação por JSON, tarefa ou agente.
//   - Exige State == FinancialSafeVerified, Evidence não vazia, Scope não vazio e VerifiedAt válido.
//   - Rejeita sempre origens não confiáveis (unknown, agent_claim, task_input).
//   - Evidências de origem simulated (EvidenceSourceSimulated) são aceitas EXCLUSIVAMENTE
//     para TransportSimulated e NUNCA podem autorizar fornecedores reais (ACP/CLI).
//   - Fornecedores reais exigem validade temporal explícita (ExpiresAt) não expirada.
func CheckFinancialSafety(providerID string, transport TransportKind, status FinancialStatus, now time.Time) error {
	if now.IsZero() {
		now = time.Now().UTC()
	}

	if !status.attested {
		return &ProviderError{
			Kind:       ErrKindFinancialBlocked,
			ProviderID: providerID,
			Message:    "execution blocked fail-closed: financial status is unattested or externally fabricated",
		}
	}

	if status.State != FinancialSafeVerified {
		return &ProviderError{
			Kind:       ErrKindFinancialBlocked,
			ProviderID: providerID,
			Message:    fmt.Sprintf("execution blocked fail-closed: financial state is %q (requires %q)", status.State, FinancialSafeVerified),
		}
	}

	if strings.TrimSpace(status.Evidence) == "" {
		return &ProviderError{
			Kind:       ErrKindFinancialBlocked,
			ProviderID: providerID,
			Message:    "execution blocked fail-closed: verified financial state lacks evidence",
		}
	}

	if strings.TrimSpace(status.Scope) == "" {
		return &ProviderError{
			Kind:       ErrKindFinancialBlocked,
			ProviderID: providerID,
			Message:    "execution blocked fail-closed: verified financial state lacks explicit scope",
		}
	}

	if status.VerifiedAt.IsZero() {
		return &ProviderError{
			Kind:       ErrKindFinancialBlocked,
			ProviderID: providerID,
			Message:    "execution blocked fail-closed: verified financial state lacks verification timestamp",
		}
	}

	switch status.Source {
	case EvidenceSourceSimulated:
		if transport != TransportSimulated {
			return &ProviderError{
				Kind:       ErrKindFinancialBlocked,
				ProviderID: providerID,
				Message:    fmt.Sprintf("execution blocked fail-closed: simulated financial evidence cannot authorize %q transport", transport),
			}
		}
	case EvidenceSourceHostPolicy, EvidenceSourceProviderOfficial:
		if status.ExpiresAt.IsZero() {
			return &ProviderError{
				Kind:       ErrKindFinancialBlocked,
				ProviderID: providerID,
				Message:    "execution blocked fail-closed: real financial evidence requires explicit expiration",
			}
		}
	default:
		return &ProviderError{
			Kind:       ErrKindFinancialBlocked,
			ProviderID: providerID,
			Message:    fmt.Sprintf("execution blocked fail-closed: untrusted financial evidence source %q", status.Source),
		}
	}

	if !status.ExpiresAt.IsZero() && !now.Before(status.ExpiresAt) {
		return &ProviderError{
			Kind:       ErrKindFinancialBlocked,
			ProviderID: providerID,
			Message:    "execution blocked fail-closed: financial evidence has expired",
		}
	}

	return nil
}

// BuildSafeEnv constrói um vetor de ambiente determinístico a partir da allowlist informada,
// descartando variáveis fora da lista e bloqueando explicitamente credenciais de API e nuvem.
//
// Por segurança, o relatório registra exclusivamente os nomes das variáveis e nunca inspeciona
// ou expõe valores de credenciais para diagnóstico.
func BuildSafeEnv(hostEnv []string, allowlist []string) ([]string, EnvSanitizationReport) {
	if len(allowlist) == 0 {
		allowlist = DefaultEnvAllowlist
	}

	allowedSet := make(map[string]struct{}, len(allowlist))
	for _, k := range allowlist {
		key := strings.TrimSpace(k)
		if key == "" || isBlockedEnvKey(key) {
			continue
		}
		allowedSet[key] = struct{}{}
	}

	keptByKey := make(map[string]string)
	blockedSet := make(map[string]struct{})
	droppedSet := make(map[string]struct{})

	for _, entry := range hostEnv {
		idx := strings.IndexByte(entry, '=')
		if idx <= 0 {
			continue
		}
		key := entry[:idx]

		if isBlockedEnvKey(key) {
			blockedSet[key] = struct{}{}
			continue
		}

		if _, ok := allowedSet[key]; !ok {
			droppedSet[key] = struct{}{}
			continue
		}

		keptByKey[key] = entry
	}

	allowedKeys := sortedKeysFromMap(keptByKey)
	safeEnv := make([]string, 0, len(allowedKeys))
	for _, k := range allowedKeys {
		safeEnv = append(safeEnv, keptByKey[k])
	}

	report := EnvSanitizationReport{
		AllowedKeys:               allowedKeys,
		BlockedKeys:               sortedKeysFromSet(blockedSet),
		DroppedKeys:               sortedKeysFromSet(droppedSet),
		ProvesFinancialSafetyOnly: false,
	}

	return safeEnv, report
}

// ValidateArgs valida argumentos de execução e rejeita flags que desativem segurança
// obrigatória ou injetem credenciais/endpoints não autorizados.
func ValidateArgs(providerID string, args []string) error {
	for _, raw := range args {
		if strings.ContainsRune(raw, '\x00') {
			return &ProviderError{
				Kind:       ErrKindForbiddenArg,
				ProviderID: providerID,
				Message:    "argument contains invalid null byte",
			}
		}

		trimmed := strings.TrimSpace(raw)
		if !strings.HasPrefix(trimmed, "-") {
			continue
		}

		flagName := normalizeFlagName(trimmed)
		if flagName == "" {
			continue
		}

		if _, forbidden := forbiddenFlags[flagName]; forbidden {
			// Nunca ecoar valores eventualmente anexados após '='.
			return &ProviderError{
				Kind:       ErrKindForbiddenArg,
				ProviderID: providerID,
				Message:    fmt.Sprintf("forbidden security or billing flag %q rejected", "--"+flagName),
			}
		}
	}
	return nil
}

func normalizeFlagName(arg string) string {
	s := strings.TrimLeft(arg, "-")
	if idx := strings.IndexByte(s, '='); idx >= 0 {
		s = s[:idx]
	}
	return strings.ToLower(strings.TrimSpace(s))
}

func isBlockedEnvKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return false
	}
	if _, exact := blockedEnvExact[upper]; exact {
		return true
	}
	for _, prefix := range blockedEnvPrefixes {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	for _, sub := range blockedEnvSubstrings {
		if strings.Contains(upper, sub) {
			return true
		}
	}
	return false
}

func sortedKeysFromMap(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedKeysFromSet(m map[string]struct{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
