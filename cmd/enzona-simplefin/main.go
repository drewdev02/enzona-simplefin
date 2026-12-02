package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/drewdev02/enzona-simplefin/internal/config"
	"github.com/drewdev02/enzona-simplefin/internal/enzona"
	"github.com/drewdev02/enzona-simplefin/internal/simplefin"
	"github.com/drewdev02/enzona-simplefin/internal/store"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		printUsage()
		return nil
	}

	cfg := config.Default()
	switch args[0] {
	case "auth":
		return runAuth(cfg, args[1:])
	case "token":
		return runToken(cfg, args[1:])
	case "sync":
		return runSync(cfg, args[1:])
	case "accounts":
		return runAccounts(cfg, args[1:])
	case "serve":
		return runServe(cfg, args[1:])
	case "help", "-h", "--help":
		printUsage()
		return nil
	default:
		printUsage()
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func printUsage() {
	fmt.Print(`enzona-simplefin - Expose EnZona accounts as a SimpleFIN Bridge server

Usage:
  enzona-simplefin <command> [flags]

Commands:
  auth login      Authenticate with EnZona via OAuth2 PKCE
  auth status     Show current EnZona session status
  auth logout     Remove stored EnZona OAuth tokens
  token create    Generate a one-time SimpleFIN Setup Token (Base64)
  token list      List pending setup tokens and active SimpleFIN clients
  token revoke    Revoke an active SimpleFIN client by username
  sync            Sync EnZona cards and recent operations to local cache
  accounts        Print cached accounts and balances
  serve           Run the SimpleFIN HTTP server

Environment variables:
  ENZONA_SIMPLEFIN_STATE   Path to state JSON (default ~/.config/enzona-simplefin/state.json)
  ENZONA_CLIENT_ID         Override EnZona OAuth2 client_id
  ENZONA_REDIRECT_URI      Override OAuth2 redirect_uri
  ENZONA_PROXY             HTTP/SOCKS5 proxy URL for EnZona requests (also honors HTTPS_PROXY)
  ENZONA_HTTP1             Set to 1/true to force HTTP/1.1 instead of HTTP/2
  ENZONA_TLS_TIMEOUT       TLS handshake timeout (default 30s)
`)
}

func runAuth(cfg config.Config, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: enzona-simplefin auth <login|status|logout>")
	}
	st, err := store.Open(cfg.StatePath)
	if err != nil {
		return err
	}

	switch args[0] {
	case "login":
		fs := flag.NewFlagSet("auth login", flag.ContinueOnError)
		noBrowser := fs.Bool("no-browser", false, "Do not attempt to open the system browser")
		redirectURI := fs.String("redirect-uri", cfg.RedirectURI, "OAuth2 redirect_uri")
		bindNetworkFlags(fs, &cfg)
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}

		pkce, err := enzona.GeneratePKCE()
		if err != nil {
			return err
		}
		authURL := enzona.AuthorizeURL(cfg.IdentityBase, cfg.ClientID, *redirectURI, cfg.Scope, pkce)

		var code string
		if isLoopbackRedirect(*redirectURI) {
			code, err = loginViaLoopback(*redirectURI, authURL, *noBrowser)
			if err != nil {
				return err
			}
		} else {
			fmt.Println("Open this URL in your browser and complete EnZona login:")
			fmt.Println()
			fmt.Println(authURL)
			fmt.Println()
			if !*noBrowser {
				_ = openBrowser(authURL)
			}
			fmt.Print("Paste the final callback URL (http://apk-callback?code=...) or authorization code: ")
			reader := bufio.NewReader(os.Stdin)
			line, err := reader.ReadString('\n')
			if err != nil {
				return err
			}
			code, err = enzona.ExtractAuthCode(line)
			if err != nil {
				return err
			}
		}

		httpClient, err := newEnzonaHTTPClient(cfg)
		if err != nil {
			return err
		}
		authClient := &enzona.AuthClient{
			IdentityBase: cfg.IdentityBase,
			ClientID:     cfg.ClientID,
			RedirectURI:  *redirectURI,
			HTTP:         httpClient,
		}
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()

		tokens, err := authClient.ExchangeCode(ctx, code, pkce)
		if err != nil {
			return err
		}
		if err := st.SaveTokens(tokens); err != nil {
			return err
		}
		username := enzona.UsernameFromIDToken(tokens.IDToken)
		fmt.Printf("Authenticated with EnZona successfully (user: %s).\n", valueOrUnknown(username))
		return nil

	case "status":
		tokens, ok := st.GetTokens()
		if !ok {
			fmt.Println("Status: logged out")
			return nil
		}
		username := enzona.UsernameFromIDToken(tokens.IDToken)
		fmt.Printf("Status: logged in\n")
		fmt.Printf("User: %s\n", valueOrUnknown(username))
		if tokens.ObtainedAt > 0 {
			fmt.Printf("Token obtained: %s\n", time.Unix(tokens.ObtainedAt, 0).Local().Format(time.RFC3339))
		}
		fmt.Printf("Accounts cached: %d\n", len(st.ListAccounts()))
		return nil

	case "logout":
		if err := st.ClearTokens(); err != nil {
			return err
		}
		fmt.Println("EnZona session cleared.")
		return nil

	default:
		return fmt.Errorf("unknown auth subcommand %q", args[0])
	}
}

func runToken(cfg config.Config, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: enzona-simplefin token <create|list|revoke>")
	}
	st, err := store.Open(cfg.StatePath)
	if err != nil {
		return err
	}

	switch args[0] {
	case "create":
		fs := flag.NewFlagSet("token create", flag.ContinueOnError)
		label := fs.String("label", "SimpleFIN Client", "Friendly label for this client")
		publicURL := fs.String("public-url", "http://"+config.DefaultListenAddr, "Base URL where this server is reachable")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		tok, err := st.CreateSetupToken(*label)
		if err != nil {
			return err
		}
		claimURL := strings.TrimRight(*publicURL, "/") + "/claim/" + tok.ID
		setupToken := base64.StdEncoding.EncodeToString([]byte(claimURL))
		fmt.Printf("Setup Token (one-time, label=%q):\n\n%s\n\n", tok.Label, setupToken)
		fmt.Printf("Claim URL: %s\n", claimURL)
		return nil

	case "list":
		setups := st.ListSetupTokens()
		clients := st.ListClients()
		fmt.Printf("Pending setup tokens (%d):\n", len(setups))
		for _, t := range setups {
			fmt.Printf("  - id=%s label=%q created=%s\n", t.ID, t.Label, time.Unix(t.CreatedAt, 0).Format(time.RFC3339))
		}
		fmt.Printf("\nAuthorized clients (%d):\n", len(clients))
		for _, c := range clients {
			lastUsed := "never"
			if c.LastUsedAt > 0 {
				lastUsed = time.Unix(c.LastUsedAt, 0).Format(time.RFC3339)
			}
			fmt.Printf("  - username=%s label=%q created=%s last_used=%s\n",
				c.Username, c.Label, time.Unix(c.CreatedAt, 0).Format(time.RFC3339), lastUsed)
		}
		return nil

	case "revoke":
		if len(args) < 2 {
			return errors.New("usage: enzona-simplefin token revoke <username>")
		}
		if err := st.RevokeClient(args[1]); err != nil {
			return err
		}
		fmt.Printf("Revoked client %s.\n", args[1])
		return nil

	default:
		return fmt.Errorf("unknown token subcommand %q", args[0])
	}
}

func runSync(cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	bindNetworkFlags(fs, &cfg)
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, err := store.Open(cfg.StatePath)
	if err != nil {
		return err
	}
	api, err := newEnzonaClient(cfg, st)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	errs := simplefin.SyncAll(ctx, api, st)
	accounts := st.ListAccounts()
	fmt.Printf("Synced %d account(s).\n", len(accounts))
	for _, e := range errs {
		fmt.Fprintf(os.Stderr, "warning [%s]: %s\n", e.Code, e.Message)
	}
	if len(errs) > 0 && len(accounts) == 0 {
		return errors.New("sync failed with no accounts available")
	}
	return nil
}

func runAccounts(cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("accounts", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "Output cached accounts as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, err := store.Open(cfg.StatePath)
	if err != nil {
		return err
	}
	accounts := st.ListAccounts()
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(accounts)
	}
	if len(accounts) == 0 {
		fmt.Println("No cached accounts. Run 'enzona-simplefin sync' first.")
		return nil
	}
	for _, a := range accounts {
		bal := "n/a"
		if a.BalanceMinor != nil {
			bal = enzona.FormatMinorUnits(*a.BalanceMinor)
		}
		fmt.Printf("- %s [%s] balance=%s %s txs=%d\n", a.Name, a.ID, bal, a.Currency, len(a.Transactions))
	}
	return nil
}

func runServe(cfg config.Config, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	listen := fs.String("listen", config.DefaultListenAddr, "Address to bind HTTP server")
	publicURL := fs.String("public-url", "", "Public base URL for SimpleFIN org/connection metadata")
	syncTTL := fs.Duration("sync-ttl", 60*time.Second, "Minimum interval between EnZona syncs triggered by /accounts")
	syncInterval := fs.Duration("sync-interval", 0, "Optional background sync interval (e.g. 15m; 0 disables)")
	bindNetworkFlags(fs, &cfg)
	if err := fs.Parse(args); err != nil {
		return err
	}

	st, err := store.Open(cfg.StatePath)
	if err != nil {
		return err
	}
	api, err := newEnzonaClient(cfg, st)
	if err != nil {
		return err
	}
	srv := &simplefin.Server{
		Store:     st,
		Enzona:    api,
		PublicURL: *publicURL,
		SyncTTL:   *syncTTL,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if *syncInterval > 0 {
		go func() {
			ticker := time.NewTicker(*syncInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					syncCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
					_ = simplefin.SyncAll(syncCtx, api, st)
					cancel()
				}
			}
		}()
	}

	httpServer := &http.Server{
		Addr:              *listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		fmt.Printf("SimpleFIN server listening on http://%s\n", *listen)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return httpServer.Shutdown(shutdownCtx)
	}
}

func bindNetworkFlags(fs *flag.FlagSet, cfg *config.Config) {
	fs.StringVar(&cfg.ProxyURL, "proxy", cfg.ProxyURL, "HTTP/SOCKS5 proxy URL for EnZona requests")
	fs.BoolVar(&cfg.ForceHTTP1, "http1", cfg.ForceHTTP1, "Force HTTP/1.1 instead of HTTP/2")
	fs.DurationVar(&cfg.TLSTimeout, "tls-timeout", cfg.TLSTimeout, "TLS handshake timeout")
}

func newEnzonaHTTPClient(cfg config.Config) (*http.Client, error) {
	return enzona.NewHTTPClient(enzona.HTTPOptions{
		ProxyURL:            cfg.ProxyURL,
		ForceHTTP1:          cfg.ForceHTTP1,
		TLSHandshakeTimeout: cfg.TLSTimeout,
	})
}

func newEnzonaClient(cfg config.Config, st *store.Store) (*enzona.Client, error) {
	httpClient, err := newEnzonaHTTPClient(cfg)
	if err != nil {
		return nil, err
	}
	authClient := &enzona.AuthClient{
		IdentityBase: cfg.IdentityBase,
		ClientID:     cfg.ClientID,
		RedirectURI:  cfg.RedirectURI,
		HTTP:         httpClient,
	}
	client := enzona.NewClient(cfg.APIBase, authClient, st)
	client.HTTP = httpClient
	return client, nil
}

func isLoopbackRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	return host == "127.0.0.1" || host == "localhost"
}

func loginViaLoopback(redirectURI, authURL string, noBrowser bool) (string, error) {
	u, err := url.Parse(redirectURI)
	if err != nil {
		return "", err
	}
	ln, err := net.Listen("tcp", u.Host)
	if err != nil {
		return "", fmt.Errorf("listen loopback callback %s: %w", u.Host, err)
	}
	defer ln.Close()

	codeCh := make(chan string, 1)
	errCh := make(chan error, 1)

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if errParam := r.URL.Query().Get("error"); errParam != "" {
				http.Error(w, "Authentication failed", http.StatusBadRequest)
				select {
				case errCh <- fmt.Errorf("oauth error: %s", errParam):
				default:
				}
				return
			}
			code := r.URL.Query().Get("code")
			if code == "" {
				http.Error(w, "Missing code parameter", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte("EnZona login complete. You may close this window."))
			select {
			case codeCh <- code:
			default:
			}
		}),
	}
	go func() {
		_ = srv.Serve(ln)
	}()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	fmt.Println("Open this URL in your browser to log in to EnZona:")
	fmt.Println(authURL)
	if !noBrowser {
		_ = openBrowser(authURL)
	}

	select {
	case code := <-codeCh:
		return code, nil
	case err := <-errCh:
		return "", err
	case <-time.After(5 * time.Minute):
		return "", errors.New("timed out waiting for OAuth callback")
	}
}

func openBrowser(rawURL string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", rawURL)
	case "linux":
		cmd = exec.Command("xdg-open", rawURL)
	default:
		return errors.New("unsupported OS for browser launch")
	}
	return cmd.Start()
}

func valueOrUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
