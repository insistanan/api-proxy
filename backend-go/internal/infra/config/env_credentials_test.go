package config

import (
	"strings"
	"testing"
)

func TestLoadEnvConfig_RejectsPublicExampleCredentials(t *testing.T) {
	for _, variable := range []string{"PROXY_ACCESS_KEY", "PROXY_LOGIN_KEY"} {
		for _, sample := range []string{"your-proxy-access-key", "your-super-strong-secret-key", "your-secure-access-key-here", "your-secure-key", "your-separate-console-password"} {
			t.Run(variable+"/"+sample, func(t *testing.T) {
				t.Setenv("ENV", "production")
				t.Setenv("PROXY_ACCESS_KEY", "fixture-custom-access-key")
				t.Setenv("PROXY_LOGIN_KEY", "")
				t.Setenv(variable, sample)
				_, err := LoadEnvConfig()
				if err == nil || !strings.Contains(err.Error(), variable) {
					t.Fatalf("生产环境接受了公开占位值: %v", err)
				}
			})
		}
	}
}
