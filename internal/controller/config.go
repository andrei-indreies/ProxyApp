/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"k8s.io/utils/ptr"
	"sigs.k8s.io/yaml"

	proxyv1alpha1 "github.com/andrei-indreies/ProxyApp/api/v1alpha1"
	traefikv1alpha1 "github.com/andrei-indreies/ProxyApp/internal/traefik/v1alpha1"
)

// DefaultEntryPoint is the default Traefik entryPoint when none is specified.
const DefaultEntryPoint = "websecure"

// TLSMode controls how TLS is configured on generated IngressRoutes for a type.
type TLSMode string

const (
	// TLSModeNone omits spec.tls on the IngressRoute so TLS is inherited from the Traefik entryPoint.
	TLSModeNone TLSMode = "none"
	// TLSModeCertResolver sets spec.tls.certResolver (and optional spec.tls.domains) on the IngressRoute.
	TLSModeCertResolver TLSMode = "certResolver"
	// TLSModeSecretName sets spec.tls.secretName on the IngressRoute.
	TLSModeSecretName TLSMode = "secretName"
)

var (
	domainSuffixPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	digitsAndDotsOnly   = regexp.MustCompile(`^[0-9.]+$`)
)

// ErrTypeDisabled indicates that a ProxyApp references a type disabled in operator configuration.
var ErrTypeDisabled = errors.New("ProxyApp type is disabled")

// TLSDomain holds a main domain and optional SANs for Traefik ACME certificate resolution.
type TLSDomain struct {
	Main string   `json:"main"`
	SANs []string `json:"sans,omitempty"`
}

// TypeTLSConfig configures IngressRoute TLS generation for one ProxyApp type.
type TypeTLSConfig struct {
	Mode         TLSMode     `json:"mode,omitempty"`
	CertResolver string      `json:"certResolver,omitempty"`
	Domains      []TLSDomain `json:"domains,omitempty"`
	SecretName   string      `json:"secretName,omitempty"`
}

// TypeConfig holds the entryPoint, domain suffix, and TLS settings for one ProxyApp type.
type TypeConfig struct {
	Enabled      *bool         `json:"enabled,omitempty"`
	EntryPoint   string        `json:"entryPoint,omitempty"`
	DomainSuffix string        `json:"domainSuffix,omitempty"`
	TLS          TypeTLSConfig `json:"tls,omitempty"`
}

// IsEnabled reports whether this ProxyApp type is enabled (defaults to true when unset).
func (tc TypeConfig) IsEnabled() bool {
	return tc.Enabled == nil || *tc.Enabled
}

// TypesConfig groups per-type configurations for public, private, and internal ProxyApps.
type TypesConfig struct {
	Public   TypeConfig `json:"public,omitempty"`
	Private  TypeConfig `json:"private,omitempty"`
	Internal TypeConfig `json:"internal,omitempty"`
}

// OperatorConfig holds the complete runtime configuration for the ProxyApp operator.
type OperatorConfig struct {
	Types TypesConfig `json:"types"`
}

// ResolvedRoute contains the validated routing parameters for a single ProxyApp.
type ResolvedRoute struct {
	Domain     string
	EntryPoint string
	TLS        *traefikv1alpha1.TLS
}

// DefaultOperatorConfig returns an OperatorConfig with entryPoints defaulting to "websecure",
// TLS mode defaulting to "none", all three types enabled, and no default domain suffixes.
// Callers must configure domain suffixes for all enabled types before NormalizeAndValidate succeeds.
func DefaultOperatorConfig() OperatorConfig {
	defaultType := func() TypeConfig {
		return TypeConfig{
			Enabled:    ptr.To(true),
			EntryPoint: DefaultEntryPoint,
			TLS: TypeTLSConfig{
				Mode: TLSModeNone,
			},
		}
	}
	return OperatorConfig{
		Types: TypesConfig{
			Public:   defaultType(),
			Private:  defaultType(),
			Internal: defaultType(),
		},
	}
}

// ConfigLoader binds CLI flags and loads OperatorConfig from defaults, an optional YAML file,
// environment variables, and explicit CLI flags (in increasing order of precedence).
type ConfigLoader struct {
	configPath string

	publicEnabled, privateEnabled, internalEnabled                   bool
	publicEntryPoint, privateEntryPoint, internalEntryPoint          string
	publicDomainSuffix, privateDomainSuffix, internalDomainSuffix    string
	publicTLSMode, privateTLSMode, internalTLSMode                   string
	publicTLSCertResolver, privateTLSCertResolver, internalTLSRes    string
	publicTLSSecretName, privateTLSSecretName, internalTLSSecretName string
}

// BindFlags registers operator configuration flags on fs.
func (l *ConfigLoader) BindFlags(fs *flag.FlagSet) {
	fs.StringVar(&l.configPath, "config", "", "Path to operator YAML configuration file (env: PROXYAPP_CONFIG).")

	fs.BoolVar(&l.publicEnabled, "public-enabled", true, "Enable the public ProxyApp type (env: PROXYAPP_PUBLIC_ENABLED).")
	fs.BoolVar(&l.privateEnabled, "private-enabled", true, "Enable the private ProxyApp type (env: PROXYAPP_PRIVATE_ENABLED).")
	fs.BoolVar(&l.internalEnabled, "internal-enabled", true, "Enable the internal ProxyApp type (env: PROXYAPP_INTERNAL_ENABLED).")

	fs.StringVar(&l.publicEntryPoint, "public-entrypoint", DefaultEntryPoint, "Traefik entryPoint for public ProxyApps (env: PROXYAPP_PUBLIC_ENTRYPOINT).")
	fs.StringVar(&l.privateEntryPoint, "private-entrypoint", DefaultEntryPoint, "Traefik entryPoint for private ProxyApps (env: PROXYAPP_PRIVATE_ENTRYPOINT).")
	fs.StringVar(&l.internalEntryPoint, "internal-entrypoint", DefaultEntryPoint, "Traefik entryPoint for internal ProxyApps (env: PROXYAPP_INTERNAL_ENTRYPOINT).")

	fs.StringVar(&l.publicDomainSuffix, "public-domain-suffix", "", "Required domain suffix for public ProxyApps (env: PROXYAPP_PUBLIC_DOMAIN_SUFFIX).")
	fs.StringVar(&l.privateDomainSuffix, "private-domain-suffix", "", "Required domain suffix for private ProxyApps (env: PROXYAPP_PRIVATE_DOMAIN_SUFFIX).")
	fs.StringVar(&l.internalDomainSuffix, "internal-domain-suffix", "", "Required domain suffix for internal ProxyApps (env: PROXYAPP_INTERNAL_DOMAIN_SUFFIX).")

	fs.StringVar(&l.publicTLSMode, "public-tls-mode", string(TLSModeNone), "TLS mode for public ProxyApps: none|certResolver|secretName (env: PROXYAPP_PUBLIC_TLS_MODE).")
	fs.StringVar(&l.privateTLSMode, "private-tls-mode", string(TLSModeNone), "TLS mode for private ProxyApps: none|certResolver|secretName (env: PROXYAPP_PRIVATE_TLS_MODE).")
	fs.StringVar(&l.internalTLSMode, "internal-tls-mode", string(TLSModeNone), "TLS mode for internal ProxyApps: none|certResolver|secretName (env: PROXYAPP_INTERNAL_TLS_MODE).")

	fs.StringVar(&l.publicTLSCertResolver, "public-tls-cert-resolver", "", "Traefik certResolver for public ProxyApps (env: PROXYAPP_PUBLIC_TLS_CERT_RESOLVER).")
	fs.StringVar(&l.privateTLSCertResolver, "private-tls-cert-resolver", "", "Traefik certResolver for private ProxyApps (env: PROXYAPP_PRIVATE_TLS_CERT_RESOLVER).")
	fs.StringVar(&l.internalTLSRes, "internal-tls-cert-resolver", "", "Traefik certResolver for internal ProxyApps (env: PROXYAPP_INTERNAL_TLS_CERT_RESOLVER).")

	fs.StringVar(&l.publicTLSSecretName, "public-tls-secret-name", "", "TLS Secret name for public ProxyApps (env: PROXYAPP_PUBLIC_TLS_SECRET_NAME).")
	fs.StringVar(&l.privateTLSSecretName, "private-tls-secret-name", "", "TLS Secret name for private ProxyApps (env: PROXYAPP_PRIVATE_TLS_SECRET_NAME).")
	fs.StringVar(&l.internalTLSSecretName, "internal-tls-secret-name", "", "TLS Secret name for internal ProxyApps (env: PROXYAPP_INTERNAL_TLS_SECRET_NAME).")
}

// Load builds and validates the final OperatorConfig after fs.Parse() has run.
func (l *ConfigLoader) Load(fs *flag.FlagSet) (OperatorConfig, error) {
	cfg := DefaultOperatorConfig()

	setFlags := make(map[string]bool)
	if fs != nil {
		fs.Visit(func(f *flag.Flag) {
			setFlags[f.Name] = true
		})
	}

	cfgPath := strings.TrimSpace(l.configPath)
	if !setFlags["config"] {
		if envPath := strings.TrimSpace(os.Getenv("PROXYAPP_CONFIG")); envPath != "" {
			cfgPath = envPath
		}
	}

	if cfgPath != "" {
		loaded, err := LoadOperatorConfigFile(cfgPath)
		if err != nil {
			return OperatorConfig{}, err
		}
		cfg = loaded
	}

	if err := applyEnvOverrides(&cfg); err != nil {
		return OperatorConfig{}, err
	}
	l.applyFlagOverrides(&cfg, setFlags)

	if err := cfg.NormalizeAndValidate(); err != nil {
		return OperatorConfig{}, err
	}
	return cfg, nil
}

// LoadOperatorConfigFile reads and parses a YAML configuration file on top of DefaultOperatorConfig.
func LoadOperatorConfigFile(path string) (OperatorConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return OperatorConfig{}, fmt.Errorf("reading config file %q: %w", path, err)
	}
	return ParseOperatorConfigYAML(data)
}

// ParseOperatorConfigYAML parses YAML bytes on top of DefaultOperatorConfig using strict field checking.
func ParseOperatorConfigYAML(data []byte) (OperatorConfig, error) {
	cfg := DefaultOperatorConfig()
	if len(strings.TrimSpace(string(data))) == 0 {
		return cfg, nil
	}
	if err := yaml.UnmarshalStrict(data, &cfg); err != nil {
		return OperatorConfig{}, fmt.Errorf("parsing operator config YAML: %w", err)
	}
	return cfg, nil
}

func applyEnvOverrides(cfg *OperatorConfig) error {
	type tierEnv struct {
		prefix string
		target *TypeConfig
	}
	tiers := []tierEnv{
		{"PROXYAPP_PUBLIC_", &cfg.Types.Public},
		{"PROXYAPP_PRIVATE_", &cfg.Types.Private},
		{"PROXYAPP_INTERNAL_", &cfg.Types.Internal},
	}
	for _, t := range tiers {
		if v, ok := lookupNonEmptyEnv(t.prefix + "ENABLED"); ok {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return fmt.Errorf("invalid boolean in %sENABLED=%q: %w", t.prefix, v, err)
			}
			t.target.Enabled = ptr.To(b)
		}
		if v, ok := lookupNonEmptyEnv(t.prefix + "ENTRYPOINT"); ok {
			t.target.EntryPoint = v
		}
		if v, ok := lookupNonEmptyEnv(t.prefix + "DOMAIN_SUFFIX"); ok {
			t.target.DomainSuffix = v
		}
		if v, ok := lookupNonEmptyEnv(t.prefix + "TLS_MODE"); ok {
			t.target.TLS.Mode = TLSMode(v)
		}
		if v, ok := lookupNonEmptyEnv(t.prefix + "TLS_CERT_RESOLVER"); ok {
			t.target.TLS.CertResolver = v
		}
		if v, ok := lookupNonEmptyEnv(t.prefix + "TLS_SECRET_NAME"); ok {
			t.target.TLS.SecretName = v
		}
	}
	return nil
}

func (l *ConfigLoader) applyFlagOverrides(cfg *OperatorConfig, setFlags map[string]bool) {
	tiers := []struct {
		prefix       string
		target       *TypeConfig
		enabled      bool
		entryPoint   string
		domainSuffix string
		tlsMode      string
		certResolver string
		secretName   string
	}{
		{"public-", &cfg.Types.Public, l.publicEnabled, l.publicEntryPoint, l.publicDomainSuffix, l.publicTLSMode, l.publicTLSCertResolver, l.publicTLSSecretName},
		{"private-", &cfg.Types.Private, l.privateEnabled, l.privateEntryPoint, l.privateDomainSuffix, l.privateTLSMode, l.privateTLSCertResolver, l.privateTLSSecretName},
		{"internal-", &cfg.Types.Internal, l.internalEnabled, l.internalEntryPoint, l.internalDomainSuffix, l.internalTLSMode, l.internalTLSRes, l.internalTLSSecretName},
	}
	for _, t := range tiers {
		if setFlags[t.prefix+"enabled"] {
			t.target.Enabled = ptr.To(t.enabled)
		}
		if setFlags[t.prefix+"entrypoint"] {
			t.target.EntryPoint = t.entryPoint
		}
		if setFlags[t.prefix+"domain-suffix"] {
			t.target.DomainSuffix = t.domainSuffix
		}
		if setFlags[t.prefix+"tls-mode"] {
			t.target.TLS.Mode = TLSMode(t.tlsMode)
		}
		if setFlags[t.prefix+"tls-cert-resolver"] {
			t.target.TLS.CertResolver = t.certResolver
		}
		if setFlags[t.prefix+"tls-secret-name"] {
			t.target.TLS.SecretName = t.secretName
		}
	}
}

// NormalizeAndValidate normalizes configured fields and verifies all required values are valid.
func (c *OperatorConfig) NormalizeAndValidate() error {
	tiers := []struct {
		name string
		cfg  *TypeConfig
	}{
		{"public", &c.Types.Public},
		{"private", &c.Types.Private},
		{"internal", &c.Types.Internal},
	}

	enabledCount := 0
	for _, t := range tiers {
		if t.cfg.Enabled == nil {
			t.cfg.Enabled = ptr.To(true)
		}
		t.cfg.EntryPoint = strings.TrimSpace(t.cfg.EntryPoint)
		t.cfg.DomainSuffix = normalizeDomain(t.cfg.DomainSuffix)
		t.cfg.TLS.Mode = TLSMode(strings.TrimSpace(string(t.cfg.TLS.Mode)))
		if t.cfg.TLS.Mode == "" {
			t.cfg.TLS.Mode = TLSModeNone
		}
		t.cfg.TLS.CertResolver = strings.TrimSpace(t.cfg.TLS.CertResolver)
		t.cfg.TLS.SecretName = strings.TrimSpace(t.cfg.TLS.SecretName)

		if !t.cfg.IsEnabled() {
			continue
		}
		enabledCount++

		if t.cfg.EntryPoint == "" {
			return fmt.Errorf("types.%s.entryPoint must not be empty", t.name)
		}
		if t.cfg.DomainSuffix == "" {
			return fmt.Errorf("types.%s.domainSuffix is required (set a domain suffix or disable types.%s.enabled)", t.name, t.name)
		}
		if !isValidDomainSuffix(t.cfg.DomainSuffix) {
			return fmt.Errorf("types.%s.domainSuffix %q is not a valid domain suffix (omit wildcards and schemes, e.g. \"example.com\")", t.name, t.cfg.DomainSuffix)
		}
		if err := validateTypeTLS(t.name, &t.cfg.TLS); err != nil {
			return err
		}
	}

	if enabledCount == 0 {
		return fmt.Errorf("at least one ProxyApp type (public, private, or internal) must be enabled")
	}

	if c.Types.Public.IsEnabled() {
		pub := c.Types.Public.DomainSuffix
		if c.Types.Private.IsEnabled() && isUnderOrEqual(pub, c.Types.Private.DomainSuffix) {
			return fmt.Errorf("types.public.domainSuffix (%q) must not be equal to or under types.private.domainSuffix (%q)", pub, c.Types.Private.DomainSuffix)
		}
		if c.Types.Internal.IsEnabled() && isUnderOrEqual(pub, c.Types.Internal.DomainSuffix) {
			return fmt.Errorf("types.public.domainSuffix (%q) must not be equal to or under types.internal.domainSuffix (%q)", pub, c.Types.Internal.DomainSuffix)
		}
	}

	return nil
}

func validateTypeTLS(typeName string, tlsCfg *TypeTLSConfig) error {
	switch tlsCfg.Mode {
	case TLSModeNone:
		if tlsCfg.CertResolver != "" || tlsCfg.SecretName != "" || len(tlsCfg.Domains) > 0 {
			return fmt.Errorf("types.%s.tls.mode is %q, so certResolver, domains, and secretName must be empty", typeName, TLSModeNone)
		}
	case TLSModeCertResolver:
		if tlsCfg.CertResolver == "" {
			return fmt.Errorf("types.%s.tls.certResolver is required when tls.mode is %q", typeName, TLSModeCertResolver)
		}
		if tlsCfg.SecretName != "" {
			return fmt.Errorf("types.%s.tls.secretName cannot be set when tls.mode is %q", typeName, TLSModeCertResolver)
		}
		for i := range tlsCfg.Domains {
			tlsCfg.Domains[i].Main = strings.TrimSpace(tlsCfg.Domains[i].Main)
			if tlsCfg.Domains[i].Main == "" {
				return fmt.Errorf("types.%s.tls.domains[%d].main must not be empty", typeName, i)
			}
			for j := range tlsCfg.Domains[i].SANs {
				tlsCfg.Domains[i].SANs[j] = strings.TrimSpace(tlsCfg.Domains[i].SANs[j])
				if tlsCfg.Domains[i].SANs[j] == "" {
					return fmt.Errorf("types.%s.tls.domains[%d].sans[%d] must not be empty", typeName, i, j)
				}
			}
		}
	case TLSModeSecretName:
		if tlsCfg.SecretName == "" {
			return fmt.Errorf("types.%s.tls.secretName is required when tls.mode is %q", typeName, TLSModeSecretName)
		}
		if tlsCfg.CertResolver != "" || len(tlsCfg.Domains) > 0 {
			return fmt.Errorf("types.%s.tls.certResolver and domains cannot be set when tls.mode is %q", typeName, TLSModeSecretName)
		}
	default:
		return fmt.Errorf("unsupported types.%s.tls.mode %q (supported: %q, %q, %q)",
			typeName, tlsCfg.Mode, TLSModeNone, TLSModeCertResolver, TLSModeSecretName)
	}
	return nil
}

// ValidateAndResolve validates rawDomain against the configured rules for appType
// and returns the normalized domain, entryPoint, and optional IngressRoute TLS block.
func ValidateAndResolve(cfg OperatorConfig, appType proxyv1alpha1.ProxyAppType, rawDomain string) (ResolvedRoute, error) {
	domain := normalizeDomain(rawDomain)
	if domain == "" {
		return ResolvedRoute{}, fmt.Errorf("domain must not be empty")
	}

	pubSuffix := normalizeDomain(cfg.Types.Public.DomainSuffix)
	privSuffix := normalizeDomain(cfg.Types.Private.DomainSuffix)
	intSuffix := normalizeDomain(cfg.Types.Internal.DomainSuffix)

	var tc TypeConfig
	switch appType {
	case proxyv1alpha1.ProxyAppTypePublic:
		tc = cfg.Types.Public
		if !tc.IsEnabled() {
			return ResolvedRoute{Domain: domain}, fmt.Errorf("%w: type %q is disabled in operator configuration", ErrTypeDisabled, appType)
		}
		if !hasSubdomain(domain, pubSuffix) {
			return ResolvedRoute{Domain: domain}, fmt.Errorf("public domain %q must be a subdomain of %q", domain, pubSuffix)
		}
		if (privSuffix != "" && isUnderOrEqual(domain, privSuffix)) || (intSuffix != "" && isUnderOrEqual(domain, intSuffix)) {
			return ResolvedRoute{Domain: domain}, fmt.Errorf("public domain %q must not be under restricted suffixes (%q, %q)", domain, privSuffix, intSuffix)
		}

	case proxyv1alpha1.ProxyAppTypePrivate:
		tc = cfg.Types.Private
		if !tc.IsEnabled() {
			return ResolvedRoute{Domain: domain}, fmt.Errorf("%w: type %q is disabled in operator configuration", ErrTypeDisabled, appType)
		}
		if !hasSingleLabelPrefix(domain, privSuffix) {
			return ResolvedRoute{Domain: domain}, fmt.Errorf("private domain %q must have exactly one label before .%s", domain, privSuffix)
		}

	case proxyv1alpha1.ProxyAppTypeInternal:
		tc = cfg.Types.Internal
		if !tc.IsEnabled() {
			return ResolvedRoute{Domain: domain}, fmt.Errorf("%w: type %q is disabled in operator configuration", ErrTypeDisabled, appType)
		}
		if !hasSingleLabelPrefix(domain, intSuffix) {
			return ResolvedRoute{Domain: domain}, fmt.Errorf("internal domain %q must have exactly one label before .%s", domain, intSuffix)
		}

	default:
		return ResolvedRoute{Domain: domain}, fmt.Errorf("unsupported ProxyApp type %q", appType)
	}

	return ResolvedRoute{
		Domain:     domain,
		EntryPoint: tc.EntryPoint,
		TLS:        buildIngressRouteTLS(tc.TLS),
	}, nil
}

func buildIngressRouteTLS(tlsCfg TypeTLSConfig) *traefikv1alpha1.TLS {
	switch tlsCfg.Mode {
	case TLSModeCertResolver:
		out := &traefikv1alpha1.TLS{
			CertResolver: tlsCfg.CertResolver,
		}
		if len(tlsCfg.Domains) > 0 {
			out.Domains = make([]traefikv1alpha1.Domain, len(tlsCfg.Domains))
			for i, d := range tlsCfg.Domains {
				var sans []string
				if len(d.SANs) > 0 {
					sans = make([]string, len(d.SANs))
					copy(sans, d.SANs)
				}
				out.Domains[i] = traefikv1alpha1.Domain{
					Main: d.Main,
					SANs: sans,
				}
			}
		}
		return out
	case TLSModeSecretName:
		return &traefikv1alpha1.TLS{
			SecretName: tlsCfg.SecretName,
		}
	default:
		return nil
	}
}

func isValidDomainSuffix(d string) bool {
	return len(d) > 0 && len(d) <= 253 && domainSuffixPattern.MatchString(d) && !digitsAndDotsOnly.MatchString(d)
}

func normalizeDomain(d string) string {
	return strings.Trim(strings.ToLower(strings.TrimSpace(d)), ".")
}

func hasSubdomain(domain, suffix string) bool {
	return suffix != "" && strings.HasSuffix(domain, "."+suffix) && len(domain) > len(suffix)+1
}

func isUnderOrEqual(domain, suffix string) bool {
	return suffix != "" && (domain == suffix || strings.HasSuffix(domain, "."+suffix))
}

func hasSingleLabelPrefix(domain, suffix string) bool {
	if !hasSubdomain(domain, suffix) {
		return false
	}
	prefix := strings.TrimSuffix(domain, "."+suffix)
	return prefix != "" && !strings.Contains(prefix, ".")
}

func lookupNonEmptyEnv(key string) (string, bool) {
	v, ok := os.LookupEnv(key)
	if !ok {
		return "", false
	}
	v = strings.TrimSpace(v)
	if v == "" {
		return "", false
	}
	return v, true
}
