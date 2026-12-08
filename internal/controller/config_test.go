package controller

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"k8s.io/utils/ptr"

	proxyv1alpha1 "github.com/andrei-indreies/ProxyApp/api/v1alpha1"
	traefikv1alpha1 "github.com/andrei-indreies/ProxyApp/internal/traefik/v1alpha1"
)

func sampleValidConfig() OperatorConfig {
	cfg := DefaultOperatorConfig()
	cfg.Types.Public.DomainSuffix = "example.com"
	cfg.Types.Private.EntryPoint = "wss-priv"
	cfg.Types.Private.DomainSuffix = "private.example.com"
	cfg.Types.Internal.EntryPoint = "wss-int"
	cfg.Types.Internal.DomainSuffix = "internal.example.com"
	return cfg
}

func TestDefaultConfigRequiresDomainSuffixes(t *testing.T) {
	cfg := DefaultOperatorConfig()
	if cfg.Types.Public.EntryPoint != "websecure" ||
		cfg.Types.Private.EntryPoint != "websecure" ||
		cfg.Types.Internal.EntryPoint != "websecure" {
		t.Fatalf("expected all entryPoints to default to websecure, got %+v", cfg.Types)
	}
	if err := cfg.NormalizeAndValidate(); err == nil {
		t.Fatal("expected NormalizeAndValidate to fail when domain suffixes are unset")
	}
}

func TestValidateAndResolve(t *testing.T) {
	cfg := sampleValidConfig()
	if err := cfg.NormalizeAndValidate(); err != nil {
		t.Fatal(err)
	}
	pub, priv, inT := proxyv1alpha1.ProxyAppTypePublic, proxyv1alpha1.ProxyAppTypePrivate, proxyv1alpha1.ProxyAppTypeInternal

	cases := []struct {
		name    string
		typ     proxyv1alpha1.ProxyAppType
		domain  string
		wantEP  string
		wantErr bool
	}{
		{"public ok", pub, "blog.example.com", "websecure", false},
		{"public multi-label ok", pub, "a.b.example.com", "websecure", false},
		{"public uppercase normalized", pub, "Blog.Example.com", "websecure", false},
		{"public apex rejected", pub, "example.com", "", true},
		{"public under private rejected", pub, "x.private.example.com", "", true},
		{"public under internal rejected", pub, "x.internal.example.com", "", true},
		{"public private apex rejected", pub, "private.example.com", "", true},
		{"public foreign rejected", pub, "other.org", "", true},
		{"public lookalike rejected", pub, "evilexample.com", "", true},

		{"private ok", priv, "truenas.private.example.com", "wss-priv", false},
		{"private two labels rejected", priv, "a.b.private.example.com", "", true},
		{"private apex rejected", priv, "private.example.com", "", true},
		{"private on internal rejected", priv, "x.internal.example.com", "", true},
		{"private on public rejected", priv, "x.example.com", "", true},

		{"internal ok", inT, "portainer.internal.example.com", "wss-int", false},
		{"internal two labels rejected", inT, "a.b.internal.example.com", "", true},
		{"internal on private rejected", inT, "x.private.example.com", "", true},

		{"unknown type", proxyv1alpha1.ProxyAppType("other"), "x.example.com", "", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := ValidateAndResolve(cfg, tc.typ, tc.domain)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
			if res.EntryPoint != tc.wantEP {
				t.Fatalf("entryPoint=%q want %q", res.EntryPoint, tc.wantEP)
			}
			if !tc.wantErr && res.TLS != nil {
				t.Fatalf("expected nil TLS for mode=none, got %+v", res.TLS)
			}
		})
	}
}

func TestPerTypeTLSResolutionAndValidation(t *testing.T) {
	yamlDoc := `
types:
  public:
    domainSuffix: Example.com.
    tls:
      mode: certResolver
      certResolver: letsencrypt
  private:
    entryPoint: wss-priv
    domainSuffix: private.example.com
    tls:
      mode: certResolver
      certResolver: dns-cf
      domains:
        - main: "*.private.example.com"
          sans:
            - private.example.com
  internal:
    entryPoint: wss-int
    domainSuffix: internal.example.com
    tls:
      mode: secretName
      secretName: internal-wildcard-tls
`
	cfg, err := ParseOperatorConfigYAML([]byte(yamlDoc))
	if err != nil {
		t.Fatalf("unexpected YAML parse error: %v", err)
	}
	if err := cfg.NormalizeAndValidate(); err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
	if cfg.Types.Public.EntryPoint != "websecure" {
		t.Fatalf("omitted entryPoint should default to websecure, got %q", cfg.Types.Public.EntryPoint)
	}

	pubRes, err := ValidateAndResolve(cfg, proxyv1alpha1.ProxyAppTypePublic, "app.example.com")
	if err != nil {
		t.Fatal(err)
	}
	wantPubTLS := &traefikv1alpha1.TLS{CertResolver: "letsencrypt"}
	if !reflect.DeepEqual(pubRes.TLS, wantPubTLS) {
		t.Fatalf("public TLS=%+v want %+v", pubRes.TLS, wantPubTLS)
	}

	privRes, err := ValidateAndResolve(cfg, proxyv1alpha1.ProxyAppTypePrivate, "nas.private.example.com")
	if err != nil {
		t.Fatal(err)
	}
	wantPrivTLS := &traefikv1alpha1.TLS{
		CertResolver: "dns-cf",
		Domains: []traefikv1alpha1.Domain{
			{Main: "*.private.example.com", SANs: []string{"private.example.com"}},
		},
	}
	if !reflect.DeepEqual(privRes.TLS, wantPrivTLS) {
		t.Fatalf("private TLS=%+v want %+v", privRes.TLS, wantPrivTLS)
	}

	intRes, err := ValidateAndResolve(cfg, proxyv1alpha1.ProxyAppTypeInternal, "git.internal.example.com")
	if err != nil {
		t.Fatal(err)
	}
	wantIntTLS := &traefikv1alpha1.TLS{SecretName: "internal-wildcard-tls"}
	if !reflect.DeepEqual(intRes.TLS, wantIntTLS) {
		t.Fatalf("internal TLS=%+v want %+v", intRes.TLS, wantIntTLS)
	}
}

func TestConfigValidationErrors(t *testing.T) {
	badYAMLs := []struct {
		name string
		doc  string
	}{
		{"unknown field", `types: {public: {domainSuffix: example.com, bogusField: true}}`},
		{"wildcard in domainSuffix", `
types:
  public: {domainSuffix: "*.example.com"}
  private: {enabled: false}
  internal: {enabled: false}
`},
		{"empty explicit entryPoint", `
types:
  public: {entryPoint: "", domainSuffix: example.com}
  private: {enabled: false}
  internal: {enabled: false}
`},
		{"all types disabled", `
types:
  public: {enabled: false}
  private: {enabled: false}
  internal: {enabled: false}
`},
		{"none mode with secretName", `
types:
  public:
    domainSuffix: example.com
    tls: {mode: none, secretName: foo}
  private: {enabled: false}
  internal: {enabled: false}
`},
		{"certResolver mode missing resolver", `
types:
  public:
    domainSuffix: example.com
    tls: {mode: certResolver}
  private: {enabled: false}
  internal: {enabled: false}
`},
		{"certResolver mode with secretName", `
types:
  public:
    domainSuffix: example.com
    tls: {mode: certResolver, certResolver: le, secretName: foo}
  private: {enabled: false}
  internal: {enabled: false}
`},
		{"secretName mode missing secret", `
types:
  public:
    domainSuffix: example.com
    tls: {mode: secretName}
  private: {enabled: false}
  internal: {enabled: false}
`},
		{"secretName mode with certResolver", `
types:
  public:
    domainSuffix: example.com
    tls: {mode: secretName, secretName: s, certResolver: le}
  private: {enabled: false}
  internal: {enabled: false}
`},
		{"unknown tls mode", `
types:
  public:
    domainSuffix: example.com
    tls: {mode: magic}
  private: {enabled: false}
  internal: {enabled: false}
`},
		{"public suffix equals private suffix", `
types:
  public: {domainSuffix: example.com}
  private: {domainSuffix: example.com}
  internal: {enabled: false}
`},
	}

	for _, tc := range badYAMLs {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := ParseOperatorConfigYAML([]byte(tc.doc))
			if err != nil {
				return
			}
			if err := cfg.NormalizeAndValidate(); err == nil {
				t.Fatalf("expected validation error for %s, got valid config %+v", tc.name, cfg)
			}
		})
	}
}

func TestDisabledType(t *testing.T) {
	cfg := DefaultOperatorConfig()
	cfg.Types.Public.DomainSuffix = "example.com"
	cfg.Types.Private.DomainSuffix = "private.example.com"
	cfg.Types.Internal.Enabled = ptr.To(false)

	if err := cfg.NormalizeAndValidate(); err != nil {
		t.Fatalf("disabled internal without domainSuffix should pass: %v", err)
	}
	_, err := ValidateAndResolve(cfg, proxyv1alpha1.ProxyAppTypeInternal, "app.internal.example.com")
	if !errors.Is(err, ErrTypeDisabled) {
		t.Fatalf("expected ErrTypeDisabled, got %v", err)
	}
}

func TestConfigLoaderPrecedence(t *testing.T) {
	dir := t.TempDir()
	cfgFile := filepath.Join(dir, "config.yaml")
	err := os.WriteFile(cfgFile, []byte(`
types:
  public:
    entryPoint: from-file
    domainSuffix: file.example.com
  private:
    enabled: false
  internal:
    enabled: false
`), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("PROXYAPP_PUBLIC_ENTRYPOINT", "from-env")
	t.Setenv("PROXYAPP_PUBLIC_DOMAIN_SUFFIX", "env.example.com")

	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	var loader ConfigLoader
	loader.BindFlags(fs)
	if err := fs.Parse([]string{
		"--config=" + cfgFile,
		"--public-domain-suffix=flag.example.com",
	}); err != nil {
		t.Fatal(err)
	}

	cfg, err := loader.Load(fs)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Types.Public.EntryPoint != "from-env" {
		t.Fatalf("env should override file entryPoint, got %q", cfg.Types.Public.EntryPoint)
	}
	if cfg.Types.Public.DomainSuffix != "flag.example.com" {
		t.Fatalf("CLI flag should override env domainSuffix, got %q", cfg.Types.Public.DomainSuffix)
	}
	if cfg.Types.Private.IsEnabled() {
		t.Fatal("private should remain disabled from file")
	}
}

func TestEffectiveScheme(t *testing.T) {
	if effectiveScheme("") != "http" || effectiveScheme("http") != "http" || effectiveScheme("https") != "https" {
		t.Fatal("unexpected scheme mapping")
	}
}
