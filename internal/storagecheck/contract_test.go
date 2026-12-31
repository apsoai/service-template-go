// Package storagecheck proves that a generated service works with the Apso
// storage contract. It holds tests only.
package storagecheck

import (
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// This stub copies the storage contract of apso-platform-server at this commit:
//   - docs/storage-api-contract.md, "Application tokens (#583)" and
//     "Download a completed version"
//   - src/extensions/Storage/storage-metadata-auth.ts, verifyMetadataApplication
//
// It does not import extensions/storage, so an error in the signer cannot hide here.
const serverCommit = "f51a828c"

const (
	bucketID  = "11111111-1111-4111-8111-111111111111"
	objectID  = "22222222-2222-4222-8222-222222222222"
	versionID = "33333333-3333-4333-8333-333333333333"
)

var (
	credential    = regexp.MustCompile(`(?i)^ApsoApplication (\S+)$`)
	tenantPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

// downloadPath is the path of one file version, which is also its key in the stub.
func downloadPath(tenant string) string {
	return "/workspaces/42/services/10/environments/staging/tenants/" + tenant +
		"/storage/buckets/" + bucketID + "/objects/" + objectID + "/versions/" + versionID + "/download"
}

// newStorageStub serves files (the bytes by download path) to a token that
// publicKey verifies at the time that now returns.
func newStorageStub(t *testing.T, publicKey *ecdsa.PublicKey, now func() time.Time, files map[string][]byte) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /workspaces/42/services/10/environments/staging/tenants/{tenant}/storage/buckets/{bucketId}/objects/{objectId}/versions/{versionId}/download",
		func(w http.ResponseWriter, r *http.Request) {
			claims, err := verify(r.Header.Get("Authorization"), publicKey, now)
			if err != nil {
				refuse(w, http.StatusUnauthorized, "Authentication required")
				return
			}
			// Only an absent claim selects the default tenant.
			tenant := "default"
			if value, present := claims["tenantId"]; present {
				tenant, _ = value.(string)
			}
			file, found := files[r.URL.Path]
			if !tenantPattern.MatchString(tenant) || tenant != r.PathValue("tenant") || !found {
				refuse(w, http.StatusNotFound, "Storage target not found")
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(file)
		})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func verify(header string, publicKey *ecdsa.PublicKey, now func() time.Time) (jwt.MapClaims, error) {
	match := credential.FindStringSubmatch(header)
	if match == nil {
		return nil, errors.New("no ApsoApplication credential")
	}
	claims := jwt.MapClaims{}
	// The default leeway of the parser is zero, as in the server.
	_, err := jwt.ParseWithClaims(match[1], claims,
		func(*jwt.Token) (any, error) { return publicKey, nil },
		jwt.WithValidMethods([]string{"ES256"}),
		jwt.WithIssuer("apso:service:10:staging"),
		jwt.WithAudience("apso-storage"),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(now),
	)
	if err != nil {
		return nil, err
	}
	subject, _ := claims["sub"].(string)
	if strings.TrimSpace(subject) == "" || claims["serviceId"] != "10" || claims["environmentId"] != "staging" {
		return nil, errors.New("wrong claims")
	}
	return claims, nil
}

func refuse(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"statusCode": status, "message": message})
}
