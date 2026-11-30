package dnsprovider

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"

	"github.com/go-acme/lego/v4/challenge"
	legodns "github.com/go-acme/lego/v4/providers/dns"
)

var environmentMu sync.Mutex

// New constructs a lego DNS provider while restoring every environment value
// it temporarily supplies for the provider constructor.
func New(name string, credentials map[string]string) (challenge.Provider, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return nil, fmt.Errorf("DNS provider is not set")
	}
	if len(credentials) == 0 {
		return nil, fmt.Errorf("DNS provider %q has no credentials", name)
	}
	environmentMu.Lock()
	defer environmentMu.Unlock()
	previous := make(map[string]*string, len(credentials))
	for envName, value := range credentials {
		old, exists := os.LookupEnv(envName)
		if exists {
			previous[envName] = &old
		} else {
			previous[envName] = nil
		}
		if err := os.Setenv(envName, value); err != nil {
			restoreEnvironment(previous)
			return nil, fmt.Errorf("DNS provider %q rejected a credential variable name", name)
		}
	}
	defer restoreEnvironment(previous)
	provider, err := legodns.NewDNSChallengeProviderByName(name)
	if err != nil {
		names := make([]string, 0, len(credentials))
		for envName := range credentials {
			names = append(names, envName)
		}
		sort.Strings(names)
		return nil, fmt.Errorf("DNS provider %q rejected credential variables %s", name, strings.Join(names, ", "))
	}
	return provider, nil
}

// Validate checks the provider and credential names without making ACME calls.
func Validate(name string, credentials map[string]string) error {
	_, err := New(name, credentials)
	return err
}

func restoreEnvironment(previous map[string]*string) {
	for name, value := range previous {
		if value == nil {
			_ = os.Unsetenv(name)
		} else {
			_ = os.Setenv(name, *value)
		}
	}
}
