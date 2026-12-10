package cliproxy

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/auth/codex"
	sdkauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/auth"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
)

type delayedRefreshFileStore struct {
	*sdkauth.FileTokenStore
	rotatedToken string
	saveEntered  chan struct{}
	releaseSave  chan struct{}
	enterOnce    sync.Once
}

func (s *delayedRefreshFileStore) Save(ctx context.Context, auth *coreauth.Auth) (string, error) {
	if auth.Metadata["refresh_token"] == s.rotatedToken {
		s.enterOnce.Do(func() { close(s.saveEntered) })
		<-s.releaseSave
	}
	return s.FileTokenStore.Save(ctx, auth)
}

type fileRotatingExecutor struct {
	issue8543RotatingExecutor
}

func (e *fileRotatingExecutor) Refresh(ctx context.Context, auth *coreauth.Auth) (*coreauth.Auth, error) {
	updated, errRefresh := e.issue8543RotatingExecutor.Refresh(ctx, auth)
	if errRefresh != nil {
		return nil, errRefresh
	}
	if auth.Provider == "codex" {
		updated.CodexRefreshPatch = codex.NewCredentialRefreshPatch(auth.Metadata, updated.Metadata, true, false)
	}
	return updated, nil
}

func TestForkShutdownPersistsRotatedFileCredentials(t *testing.T) {
	// An explicit fixture directory lets the image rehearsal reuse the exact
	// synthetic files produced by this test, after a save held past 10 seconds.
	fixtureDir := os.Getenv("CPA_SHUTDOWN_FIXTURE_DIR")
	hold := 50 * time.Millisecond
	if fixtureDir != "" {
		hold = 12 * time.Second
	}
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			dir := t.TempDir()
			const rotatedToken = "synthetic-rotated-token"
			store := &delayedRefreshFileStore{
				FileTokenStore: sdkauth.NewFileTokenStore(),
				rotatedToken:   rotatedToken,
				saveEntered:    make(chan struct{}),
				releaseSave:    make(chan struct{}),
			}
			store.SetBaseDir(dir)
			defer func() {
				select {
				case <-store.releaseSave:
				default:
					close(store.releaseSave)
				}
			}()

			cfg := &config.Config{AuthAutoRefreshWorkers: 1}
			manager := coreauth.NewManager(store, nil, nil)
			manager.SetConfig(cfg)
			manager.RegisterExecutor(&fileRotatingExecutor{
				issue8543RotatingExecutor: issue8543RotatingExecutor{provider: provider, newToken: rotatedToken},
			})
			fileName := provider + "-shutdown-fixture.json"
			if _, errRegister := manager.Register(context.Background(), &coreauth.Auth{
				ID:       fileName,
				FileName: fileName,
				Provider: provider,
				Status:   coreauth.StatusActive,
				Runtime:  issue8543RefreshEvaluator{wantToken: rotatedToken},
				Metadata: map[string]any{
					"type":          provider,
					"access_token":  "synthetic-old-access",
					"refresh_token": "synthetic-old-refresh",
					"expired":       time.Now().Add(14 * 24 * time.Hour).UTC().Format(time.RFC3339),
				},
			}); errRegister != nil {
				t.Fatalf("register auth: %v", errRegister)
			}

			runCtx, runCancel := context.WithCancel(context.Background())
			defer runCancel()
			service := &Service{cfg: cfg, coreManager: manager, runCancel: runCancel}
			manager.StartAutoRefresh(runCtx, time.Millisecond)
			select {
			case <-store.saveEntered:
			case <-time.After(5 * time.Second):
				t.Fatal("auto-refresh did not reach the file store")
			}

			stopCtx, stopCancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer stopCancel()
			stopped := make(chan error, 1)
			go func() { stopped <- service.Shutdown(stopCtx) }()
			select {
			case errShutdown := <-stopped:
				t.Fatalf("shutdown returned before saving the rotated credential: %v", errShutdown)
			case <-time.After(hold):
			}
			close(store.releaseSave)
			select {
			case errShutdown := <-stopped:
				if errShutdown != nil {
					t.Fatalf("shutdown: %v", errShutdown)
				}
			case <-stopCtx.Done():
				t.Fatal("shutdown did not finish after releasing the credential save")
			}

			reopened := sdkauth.NewFileTokenStore()
			reopened.SetBaseDir(dir)
			entries, errList := reopened.List(context.Background())
			if errList != nil {
				t.Fatalf("reopen credentials: %v", errList)
			}
			if len(entries) != 1 || entries[0].Provider != provider {
				t.Fatalf("expected one %s credential, got %d entries", provider, len(entries))
			}
			if entries[0].Metadata["refresh_token"] != rotatedToken || entries[0].Metadata["access_token"] != "access-"+rotatedToken {
				t.Fatal("reopened credential did not contain both rotated tokens")
			}
			if fixtureDir != "" {
				fixture, errRead := os.ReadFile(filepath.Join(dir, fileName))
				if errRead != nil {
					t.Fatalf("read synthetic credential: %v", errRead)
				}
				if errWrite := os.WriteFile(filepath.Join(fixtureDir, fileName), fixture, 0o600); errWrite != nil {
					t.Fatalf("write synthetic credential fixture: %v", errWrite)
				}
			}
		})
	}
}
