// Package storage signs the application tokens that the Apso storage API accepts.
package storage

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const tokenLife = 300 * time.Second

var (
	tenantPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	servicePattern = regexp.MustCompile(`^[1-9][0-9]*$`)
)

// Caller is the user and the tenant that a token represents.
//
// Take both values from the verified session. Do not take them from the
// request path, query or body, because a user could then select another tenant.
type Caller struct {
	// Subject is the ID of the user.
	Subject string
	// TenantID is the storage tenant. A service without tenants uses "default".
	TenantID string
}

// CreateToken returns a token for the storage API. The token is valid for 300 seconds.
//
// The platform sets APSO_STORAGE_SIGNING_KEY, SERVICE_ID and APSO_ENVIRONMENT
// on a deployed service. CreateToken reads them on each call, so a service
// without storage starts without them. No error contains a value or the key.
func CreateToken(caller Caller) (string, error) {
	if strings.TrimSpace(caller.Subject) == "" {
		return "", errors.New("storage: Subject must not be blank")
	}
	if !tenantPattern.MatchString(caller.TenantID) {
		return "", errors.New("storage: TenantID must have 1 to 128 ASCII letters, digits, underscores or hyphens")
	}
	// APSO_SERVICE_ID is the stack ID. The storage API refuses it.
	serviceID := os.Getenv("SERVICE_ID")
	if !servicePattern.MatchString(serviceID) {
		return "", errors.New("storage: SERVICE_ID must be a positive integer")
	}
	environment := os.Getenv("APSO_ENVIRONMENT")
	if environment != "staging" && environment != "production" {
		return "", errors.New(`storage: APSO_ENVIRONMENT must be "staging" or "production"`)
	}
	key, err := signingKey()
	if err != nil {
		return "", err
	}

	now := time.Now()
	// jwt.RegisteredClaims encodes aud as an array. The contract uses a string.
	token, err := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{
		"iss":           "apso:service:" + serviceID + ":" + environment,
		"aud":           "apso-storage",
		"serviceId":     serviceID,
		"environmentId": environment,
		"sub":           caller.Subject,
		"tenantId":      caller.TenantID,
		"iat":           now.Unix(),
		"exp":           now.Add(tokenLife).Unix(),
	}).SignedString(key)
	if err != nil {
		return "", errors.New("storage: the token could not be signed with APSO_STORAGE_SIGNING_KEY")
	}
	return token, nil
}

func signingKey() (*ecdsa.PrivateKey, error) {
	invalid := errors.New("storage: APSO_STORAGE_SIGNING_KEY must be a PKCS#8 PEM private key on curve P-256")
	block, _ := pem.Decode([]byte(os.Getenv("APSO_STORAGE_SIGNING_KEY")))
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, invalid
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, invalid
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, invalid
	}
	return key, nil
}
