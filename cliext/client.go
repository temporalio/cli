package cliext

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/proxy"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/contrib/envconfig"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/log"
	"google.golang.org/grpc"
)

// addressNamespaceTemplate is the placeholder in addresses that gets replaced with the namespace.
const addressNamespaceTemplate = "${namespace}"

// defaultCodecConcurrencyLimit is the default maximum number of concurrent
// inbound requests to a remote payload codec server while visiting a gRPC response.
const defaultCodecConcurrencyLimit = 16

// ClientOptionsBuilder contains options for building SDK client.Options.
type ClientOptionsBuilder struct {
	// CommonOptions contains common CLI options including profile config.
	CommonOptions CommonOptions
	// ClientOptions contains the client configuration from flags.
	ClientOptions ClientOptions
	// EnvLookup is the environment variable lookup function.
	// If nil, environment variables are not used for profile loading.
	EnvLookup envconfig.EnvLookup
	// Logger is the slog logger to use for the client. If set, it will be
	// wrapped with the SDK's structured logger adapter.
	Logger *slog.Logger

	// PayloadCodec is populated by Build when a remote payload codec is
	// configured. Callers can use it to decode payloads outside the gRPC
	// interceptor chain (e.g. payloads nested inside opaque proto bytes).
	PayloadCodec converter.PayloadCodec
}

type oauthCredentials struct {
	builder        *ClientOptionsBuilder
	config         *OAuthConfig
	configFilePath string
	profileName    string
}

// Build creates SDK client.Options from the builder configuration.
//
// Note: If CommonOptions.ClientConnectTimeout is set, callers should apply it
// as a context timeout when dialing.
func (b *ClientOptionsBuilder) Build(ctx context.Context) (client.Options, error) {
	cfg := b.ClientOptions
	common := b.CommonOptions

	// Load a client config profile if configured
	var profile envconfig.ClientConfigProfile
	if !common.DisableConfigFile || !common.DisableConfigEnv {
		var err error
		profile, err = envconfig.LoadClientConfigProfile(envconfig.LoadClientConfigProfileOptions{
			ConfigFilePath:    common.ConfigFile,
			ConfigFileProfile: common.Profile,
			DisableFile:       common.DisableConfigFile,
			DisableEnv:        common.DisableConfigEnv,
			EnvLookup:         b.EnvLookup,
		})
		if err != nil {
			return client.Options{}, fmt.Errorf("failed loading client config: %w", err)
		}
	}

	// To support legacy TLS environment variables, if they are present, we will
	// have them force-override anything loaded from existing file or env
	if !common.DisableConfigEnv && b.EnvLookup != nil {
		oldEnvTLSCert, _ := b.EnvLookup.LookupEnv("TEMPORAL_TLS_CERT")
		oldEnvTLSCertData, _ := b.EnvLookup.LookupEnv("TEMPORAL_TLS_CERT_DATA")
		oldEnvTLSKey, _ := b.EnvLookup.LookupEnv("TEMPORAL_TLS_KEY")
		oldEnvTLSKeyData, _ := b.EnvLookup.LookupEnv("TEMPORAL_TLS_KEY_DATA")
		oldEnvTLSCA, _ := b.EnvLookup.LookupEnv("TEMPORAL_TLS_CA")
		oldEnvTLSCAData, _ := b.EnvLookup.LookupEnv("TEMPORAL_TLS_CA_DATA")
		if oldEnvTLSCert != "" || oldEnvTLSCertData != "" ||
			oldEnvTLSKey != "" || oldEnvTLSKeyData != "" ||
			oldEnvTLSCA != "" || oldEnvTLSCAData != "" {
			if profile.TLS == nil {
				profile.TLS = &envconfig.ClientConfigTLS{}
			}
			if oldEnvTLSCert != "" {
				profile.TLS.ClientCertPath = oldEnvTLSCert
			}
			if oldEnvTLSCertData != "" {
				profile.TLS.ClientCertData = []byte(oldEnvTLSCertData)
			}
			if oldEnvTLSKey != "" {
				profile.TLS.ClientKeyPath = oldEnvTLSKey
			}
			if oldEnvTLSKeyData != "" {
				profile.TLS.ClientKeyData = []byte(oldEnvTLSKeyData)
			}
			if oldEnvTLSCA != "" {
				profile.TLS.ServerCACertPath = oldEnvTLSCA
			}
			if oldEnvTLSCAData != "" {
				profile.TLS.ServerCACertData = []byte(oldEnvTLSCAData)
			}
		}
	}

	// Override some values in client config profile that come from flags. Some
	// flags, like address and namespace, have defaults, but we don't want to
	// override the profile version unless it was _explicitly_ set.
	if cfg.FlagSet != nil && cfg.FlagSet.Changed("address") {
		profile.Address = cfg.Address
	} else if profile.Address == "" {
		profile.Address = cfg.Address
	}
	var namespaceExplicitlySet bool
	if cfg.FlagSet != nil && cfg.FlagSet.Changed("namespace") {
		namespaceExplicitlySet = true
		profile.Namespace = cfg.Namespace
	} else if profile.Namespace != "" {
		namespaceExplicitlySet = true
	} else {
		profile.Namespace = cfg.Namespace
	}

	// Replace templated namespace in address, if present.
	addressHasNamespaceTemplate := strings.Contains(profile.Address, addressNamespaceTemplate)
	if addressHasNamespaceTemplate {
		profile.Address = strings.ReplaceAll(profile.Address, addressNamespaceTemplate, profile.Namespace)
	}

	// Set API key on profile if provided
	if cfg.ApiKey != "" {
		profile.APIKey = cfg.ApiKey
	}

	// Set client authority on profile if provided
	if cfg.ClientAuthority != "" {
		profile.Authority = cfg.ClientAuthority
	}

	// Handle gRPC metadata from flags.
	if len(cfg.GrpcMeta) > 0 {
		grpcMetaFromArg, err := parseKeyValuePairs(cfg.GrpcMeta)
		if err != nil {
			return client.Options{}, fmt.Errorf("invalid gRPC meta: %w", err)
		}
		if len(profile.GRPCMeta) == 0 {
			profile.GRPCMeta = make(map[string]string, len(cfg.GrpcMeta))
		}
		for k, v := range grpcMetaFromArg {
			profile.GRPCMeta[k] = v
		}
	}

	// If any of these TLS values are present, set TLS if not set, and set values.
	// NOTE: This means that tls=false does not explicitly disable TLS when set
	// via envconfig.
	if cfg.Tls ||
		cfg.TlsCertPath != "" || cfg.TlsKeyPath != "" || cfg.TlsCaPath != "" ||
		cfg.TlsCertData != "" || cfg.TlsKeyData != "" || cfg.TlsCaData != "" {
		if profile.TLS == nil {
			profile.TLS = &envconfig.ClientConfigTLS{}
		}
		if cfg.TlsCertPath != "" {
			profile.TLS.ClientCertPath = cfg.TlsCertPath
		}
		if cfg.TlsCertData != "" {
			profile.TLS.ClientCertData = []byte(cfg.TlsCertData)
		}
		if cfg.TlsKeyPath != "" {
			profile.TLS.ClientKeyPath = cfg.TlsKeyPath
		}
		if cfg.TlsKeyData != "" {
			profile.TLS.ClientKeyData = []byte(cfg.TlsKeyData)
		}
		if cfg.TlsCaPath != "" {
			profile.TLS.ServerCACertPath = cfg.TlsCaPath
		}
		if cfg.TlsCaData != "" {
			profile.TLS.ServerCACertData = []byte(cfg.TlsCaData)
		}
		if cfg.TlsServerName != "" {
			profile.TLS.ServerName = cfg.TlsServerName
		}
		if cfg.TlsDisableHostVerification {
			profile.TLS.DisableHostVerification = cfg.TlsDisableHostVerification
		}
	}

	// If TLS is explicitly disabled (--tls=false), we turn it off. Otherwise it may be
	// implicitly enabled if API key or any other TLS setting is set.
	if cfg.FlagSet != nil && cfg.FlagSet.Changed("tls") && !cfg.Tls {
		profile.TLS = &envconfig.ClientConfigTLS{Disabled: true}
	}

	// If codec endpoint is set, create codec setting regardless. But if auth is
	// set, it only overrides if codec is present.
	if cfg.CodecEndpoint != "" {
		if profile.Codec == nil {
			profile.Codec = &envconfig.ClientConfigCodec{}
		}
		profile.Codec.Endpoint = cfg.CodecEndpoint
	}
	if cfg.CodecAuth != "" && profile.Codec != nil {
		profile.Codec.Auth = cfg.CodecAuth
	}

	// Convert profile to client options.
	clientOpts, err := profile.ToClientOptions(envconfig.ToClientOptionsRequest{})
	if err != nil {
		return client.Options{}, fmt.Errorf("failed to build client options: %w", err)
	}

	// Set client authority if provided.
	if cfg.ClientAuthority != "" {
		clientOpts.ConnectionOptions.Authority = cfg.ClientAuthority
	}

	// Set identity if provided.
	if cfg.Identity != "" {
		clientOpts.Identity = cfg.Identity
	}

	// Set logger if provided.
	if b.Logger != nil {
		clientOpts.Logger = log.NewStructuredLogger(b.Logger)
	}

	// Attempt to configure OAuth config if no API key is set and config file is enabled.
	if cfg.ApiKey == "" && !common.DisableConfigFile {
		result, err := LoadClientOAuth(LoadClientOAuthOptions{
			ConfigFilePath: common.ConfigFile,
			ProfileName:    common.Profile,
			EnvLookup:      b.EnvLookup,
		})
		if err != nil {
			return client.Options{}, fmt.Errorf("failed to load OAuth config: %w", err)
		}
		// Only set credentials if OAuth is configured with an access token
		if result.OAuth != nil && result.OAuth.Token != nil && result.OAuth.Token.AccessToken != "" {
			// Error if OAuth is configured with templated address but namespace was not explicitly set.
			if addressHasNamespaceTemplate && !namespaceExplicitlySet {
				return client.Options{}, fmt.Errorf(
					"namespace is required to be set via `--namespace` or configured in profile.")
			}
			creds := &oauthCredentials{
				builder:        b,
				config:         result.OAuth,
				configFilePath: result.ConfigFilePath,
				profileName:    result.ProfileName,
			}
			clientOpts.Credentials = client.NewAPIKeyDynamicCredentials(creds.getToken)
		}
	}

	// Remote codec
	if profile.Codec != nil && profile.Codec.Endpoint != "" {
		codecHeaders, err := parseKeyValuePairs(cfg.CodecHeader)
		if err != nil {
			return client.Options{}, fmt.Errorf("invalid codec headers: %w", err)
		}
		codecConcurrency, err := resolveCodecConcurrency(cfg)
		if err != nil {
			return client.Options{}, err
		}
		payloadCodec := newRemotePayloadCodec(
			profile.Namespace, profile.Codec.Endpoint, profile.Codec.Auth, codecHeaders, codecConcurrency)
		interceptor, err := newPayloadCodecGRPCClientInterceptor(payloadCodecInterceptorOptions{
			codec:                    payloadCodec,
			outboundConcurrencyLimit: 0,
			inboundConcurrencyLimit:  codecConcurrency,
		})
		if err != nil {
			return client.Options{}, fmt.Errorf("failed creating payload codec interceptor: %w", err)
		}
		clientOpts.ConnectionOptions.DialOptions = append(
			clientOpts.ConnectionOptions.DialOptions, grpc.WithChainUnaryInterceptor(interceptor))
		b.PayloadCodec = payloadCodec
	}

	// Set connect timeout for GetSystemInfo if provided.
	if common.ClientConnectTimeout != 0 {
		clientOpts.ConnectionOptions.GetSystemInfoTimeout = common.ClientConnectTimeout.Duration()
	}

	return clientOpts, nil
}

// parseKeyValuePairs parses a slice of "KEY=VALUE" strings into a map.
func parseKeyValuePairs(pairs []string) (map[string]string, error) {
	result := make(map[string]string, len(pairs))
	for _, pair := range pairs {
		parts := strings.SplitN(pair, "=", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid format %q, expected KEY=VALUE", pair)
		}
		result[parts[0]] = parts[1]
	}
	return result, nil
}

func resolveCodecConcurrency(cfg ClientOptions) (int, error) {
	if cfg.CodecConcurrency < 0 {
		return 0, fmt.Errorf("invalid codec concurrency %d: must be >= 1", cfg.CodecConcurrency)
	}
	if cfg.CodecConcurrency == 0 {
		if cfg.FlagSet != nil && cfg.FlagSet.Changed("codec-concurrency") {
			return 0, fmt.Errorf("invalid codec concurrency 0: must be >= 1")
		}
		return defaultCodecConcurrencyLimit, nil
	}
	return cfg.CodecConcurrency, nil
}

type payloadCodecInterceptorOptions struct {
	codec                    converter.PayloadCodec
	outboundConcurrencyLimit int
	inboundConcurrencyLimit  int
}

func newPayloadCodecGRPCClientInterceptor(
	opts payloadCodecInterceptorOptions,
) (grpc.UnaryClientInterceptor, error) {
	// Shared across all concurrent gRPC invocations on this client (such as
	// `workflow trace`) so active inbound /decode calls never exceed the configured limit.
	var inboundSem chan struct{}
	if opts.inboundConcurrencyLimit > 0 {
		inboundSem = make(chan struct{}, opts.inboundConcurrencyLimit)
	}
	return proxy.NewPayloadVisitorInterceptor(proxy.PayloadVisitorInterceptorOptions{
		Outbound: &proxy.VisitPayloadsOptions{
			Visitor: func(_ *proxy.VisitPayloadsContext, payloads []*commonpb.Payload) ([]*commonpb.Payload, error) {
				return opts.codec.Encode(payloads)
			},
			SkipSearchAttributes: true,
			ConcurrencyLimit:     opts.outboundConcurrencyLimit,
		},
		Inbound: &proxy.VisitPayloadsOptions{
			Visitor: func(vpc *proxy.VisitPayloadsContext, payloads []*commonpb.Payload) ([]*commonpb.Payload, error) {
				if inboundSem != nil {
					if err := vpc.Err(); err != nil {
						return nil, err
					}
					select {
					case inboundSem <- struct{}{}:
						defer func() { <-inboundSem }()
					case <-vpc.Done():
						return nil, vpc.Err()
					}
				}
				return opts.codec.Decode(payloads)
			},
			SkipSearchAttributes: true,
			ConcurrencyLimit:     opts.inboundConcurrencyLimit,
		},
	})
}

// newRemotePayloadCodec constructs a remote payload codec from the configured endpoint,
// auth, and headers. The returned codec can be used both inside a gRPC interceptor and
// to decode payloads nested inside opaque proto bytes (e.g. system Nexus operation inputs).
func newRemotePayloadCodec(
	namespace string,
	codecEndpoint string,
	codecAuth string,
	codecHeaders map[string]string,
	maxConnsPerHost int,
) converter.PayloadCodec {
	codecEndpoint = strings.ReplaceAll(codecEndpoint, "{namespace}", namespace)
	var httpClient http.Client
	if maxConnsPerHost > 0 {
		if defaultTransport, ok := http.DefaultTransport.(*http.Transport); ok {
			transport := defaultTransport.Clone()
			transport.MaxIdleConnsPerHost = maxConnsPerHost
			transport.MaxConnsPerHost = maxConnsPerHost
			httpClient.Transport = transport
		}
	}
	return converter.NewRemotePayloadCodec(
		converter.RemotePayloadCodecOptions{
			Endpoint: codecEndpoint,
			Client:   httpClient,
			ModifyRequest: func(req *http.Request) error {
				req.Header.Set("X-Namespace", namespace)
				for headerName, headerValue := range codecHeaders {
					req.Header.Set(headerName, headerValue)
				}
				if codecAuth != "" {
					req.Header.Set("Authorization", codecAuth)
				}
				return nil
			},
		},
	)
}

func (c *oauthCredentials) getToken(ctx context.Context) (string, error) {
	curAccessToken := c.config.Token.AccessToken

	tokenSource := c.config.newTokenSource(ctx)
	token, err := tokenSource.Token()
	if err != nil {
		return "", err
	}

	// If the token was refreshed, persist it back to the config file
	if token.AccessToken != curAccessToken {
		c.config.Token = token

		// Persist the updated token to the config file
		if err := StoreClientOAuth(StoreClientOAuthOptions{
			ConfigFilePath: c.configFilePath,
			ProfileName:    c.profileName,
			OAuth:          c.config,
			EnvLookup:      c.builder.EnvLookup,
		}); err != nil {
			// Log the error but don't fail the request - the token is still valid in memory
			if c.builder.Logger != nil {
				c.builder.Logger.Warn("Failed to persist refreshed OAuth token to config file", "error", err)
			}
		}
	}

	return token.AccessToken, nil
}
