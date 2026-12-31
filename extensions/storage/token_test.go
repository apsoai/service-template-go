package storage

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

// newKey returns a new key pair and the private key as PKCS#8 PEM.
func newKey(t *testing.T, curve elliptic.Curve) (*ecdsa.PublicKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return &key.PublicKey, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// configure sets the variables that the platform sets, and returns the public key.
func configure(t *testing.T) *ecdsa.PublicKey {
	t.Helper()
	public, private := newKey(t, elliptic.P256())
	t.Setenv("APSO_STORAGE_SIGNING_KEY", private)
	t.Setenv("SERVICE_ID", "10")
	t.Setenv("APSO_SERVICE_ID", "stack-abc123")
	t.Setenv("APSO_ENVIRONMENT", "staging")
	return public
}

// refused checks that CreateToken returns no token and an error that names name.
func refused(t *testing.T, caller Caller, name string) error {
	t.Helper()
	token, err := CreateToken(caller)
	if token != "" {
		t.Error("CreateToken returned a token, want an empty string")
	}
	if err == nil {
		t.Fatalf("CreateToken returned no error, want an error that names %s", name)
	}
	if !strings.Contains(err.Error(), name) {
		t.Errorf("error %q does not name %s", err, name)
	}
	return err
}

func TestCreateToken(t *testing.T) {
	valid := Caller{Subject: "u1", TenantID: "tenant-a"}

	t.Run("[16.9] Sign a token with the claims of the storage contract", func(t *testing.T) {
		public := configure(t)
		token, err := CreateToken(valid)
		if err != nil {
			t.Fatal(err)
		}
		claims := jwt.MapClaims{}
		_, err = jwt.ParseWithClaims(token, claims,
			func(*jwt.Token) (any, error) { return public, nil },
			jwt.WithValidMethods([]string{"ES256"}))
		if err != nil {
			t.Fatalf("the public key does not verify the token: %v", err)
		}
		// The type is part of each comparison: aud must be a string, not an array.
		for name, want := range map[string]any{
			"iss":           "apso:service:10:staging",
			"aud":           "apso-storage",
			"serviceId":     "10",
			"environmentId": "staging",
			"sub":           "u1",
			"tenantId":      "tenant-a",
		} {
			if text, ok := claims[name].(string); !ok || text != want {
				t.Errorf("claim %s is %#v, want %#v", name, claims[name], want)
			}
		}
		iat, iatOK := claims["iat"].(float64)
		exp, expOK := claims["exp"].(float64)
		if !iatOK || !expOK || exp-iat != 300 {
			t.Errorf("iat is %v and exp is %v, want a difference of 300 seconds", claims["iat"], claims["exp"])
		}
	})

	t.Run("[16.10] Refuse to sign when the platform configuration is absent or not valid", func(t *testing.T) {
		_, p384 := newKey(t, elliptic.P384())
		for _, row := range []struct{ name, variable, value string }{
			{"empty key", "APSO_STORAGE_SIGNING_KEY", ""},
			{"text that is not a key", "APSO_STORAGE_SIGNING_KEY", "not-a-key"},
			{"P-384 key", "APSO_STORAGE_SIGNING_KEY", p384},
			{"empty service", "SERVICE_ID", ""},
			{"stack ID", "SERVICE_ID", "stack-abc123"},
			{"leading zero", "SERVICE_ID", "010"},
			{"empty environment", "APSO_ENVIRONMENT", ""},
			{"environment with a colon", "APSO_ENVIRONMENT", "staging:x"},
		} {
			t.Run(row.variable+" "+row.name, func(t *testing.T) {
				configure(t)
				t.Setenv(row.variable, row.value)
				err := refused(t, valid, row.variable)
				if row.value != "" && strings.Contains(err.Error(), row.value) {
					t.Error("the error contains the value of the variable")
				}
				if strings.Contains(err.Error(), "BEGIN") {
					t.Error("the error contains a private key")
				}
			})
		}
	})

	t.Run("[16.11] Refuse to sign for a subject or tenant that is not valid", func(t *testing.T) {
		configure(t)
		for _, tenant := range []string{"", "a/b", strings.Repeat("a", 129)} {
			refused(t, Caller{Subject: "u1", TenantID: tenant}, "TenantID")
		}
		for _, subject := range []string{"", " "} {
			refused(t, Caller{Subject: subject, TenantID: "tenant-a"}, "Subject")
		}
	})
}
