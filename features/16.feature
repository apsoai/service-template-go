@issue-16
Feature: Use Apso storage from a generated Go service
  As a developer of a generated Go service
  I want the service to sign the application token that the storage contract accepts
  So that a user of one tenant can read authorized files of that tenant only

  Background:
    Given the test creates an ES256 key pair at run time
    And SERVICE_ID is "10", APSO_SERVICE_ID is "stack-abc123" and APSO_ENVIRONMENT is "staging"
    And APSO_STORAGE_SIGNING_KEY has the PKCS#8 PEM private key

  @e2e @smoke @positive
  Scenario: [16.1] Generate and start a service with a declared storage bucket
    Given a temporary copy of the template has entity "Note" and storage bucket "documents" in ".apsorc"
    When I run "apso generate", "go mod tidy", "swag init" and "go build" in that directory
    Then each command exits with status 0
    When I start the built service with a local PGlite database and DATABASE_SYNC "true"
    Then GET "/health" returns status 200 with JSON "status" equal to "ok"

  @e2e @critical @positive
  Scenario: [16.2] Generate and start a service without a storage declaration
    Given a temporary copy of the template has entity "Note" and no "storage" key in ".apsorc"
    And APSO_STORAGE_SIGNING_KEY is not set
    When I run "apso generate", "go mod tidy", "swag init" and "go build" in that directory
    Then each command exits with status 0
    When I start the built service with a local PGlite database and DATABASE_SYNC "true"
    Then GET "/health" returns status 200 with JSON "status" equal to "ok"
    And ".apsorc" has no "storage" key

  @e2e @critical @positive
  Scenario: [16.3] Read an authorized file with a token from the generated service
    Given the storage stub holds a file with bytes "test" for tenant "tenant-a" of service 10 in environment "staging"
    And the signer of the generated service signs a token for subject "u1" and tenant "tenant-a"
    When the application downloads the file of tenant "tenant-a" with that token
    Then the response status is 200
    And the response bytes equal "test"

  @e2e @critical @negative @security
  Scenario: [16.4] Refuse a token of another tenant
    Given the storage stub holds a file with bytes "test" for tenant "tenant-a" of service 10 in environment "staging"
    And the signer of the generated service signs a token for subject "u2" and tenant "tenant-b"
    When the application downloads the file of tenant "tenant-a" with that token
    Then the response status is 404
    And the error says "Storage target not found"

  @e2e @critical @negative @security
  Scenario: [16.5] Refuse an expired token
    Given the signer of the generated service signs a token for subject "u1" and tenant "tenant-a"
    And the clock of the storage stub is 301 seconds after the "iat" claim of the token
    When the application downloads the file of tenant "tenant-a" with that token
    Then the response status is 401
    And the error says "Authentication required"

  @e2e @critical @negative @security
  Scenario: [16.6] Keep provider keys and the signing key out of the generated files
    Given R2_ACCESS_KEY_ID, R2_SECRET_ACCESS_KEY and APSO_STORAGE_SIGNING_KEY have unique test values
    When I run "apso generate", "swag init" and "go build" in the directory with bucket "documents"
    Then no generated file, configuration file or built binary contains one of the test values
    And no generated file or configuration file contains "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY" or a PEM private key

  @e2e @regression @edge-case
  Scenario: [16.7] Keep the storage declaration and the signer after a second generation and build
    Given the directory with bucket "documents" has a new field "body" on entity "Note" in ".apsorc"
    And the test records the bytes of ".apsorc" and "extensions/storage/token.go"
    When I run "apso generate", "go mod tidy", "swag init" and "go build" in that directory
    Then each command exits with status 0
    And "autogen/models/note.go" contains the new field "body"
    And ".apsorc" and "extensions/storage/token.go" have the recorded bytes
    When I start the built service with a local PGlite database and DATABASE_SYNC "true"
    Then GET "/health" returns status 200 with JSON "status" equal to "ok"
    When the signer of the generated service signs a token for subject "u1" and tenant "tenant-a"
    And the application downloads the file of tenant "tenant-a" with that token
    Then the response status is 200

  @e2e @regression @positive
  Scenario: [16.8] Record the tested versions
    Given the test uses the default CLI version
    When I read "cliVersion" from ".apso/autogen.lock" in the directory with bucket "documents"
    Then the table "Tested versions" in "README.md" contains that CLI version
    And the table contains the Go version of "go.mod" and the server contract commit "f51a828c"

  @api @critical @positive
  Scenario: [16.9] Sign a token with the claims of the storage contract
    When I call CreateToken with subject "u1" and tenant "tenant-a"
    Then the public key verifies the token with algorithm "ES256"
    And "iss" is "apso:service:10:staging" and "aud" is the string "apso-storage"
    And "serviceId" is the string "10" and "environmentId" is "staging"
    And "sub" is "u1" and "tenantId" is "tenant-a"
    And "exp" is 300 seconds after "iat"

  @api @critical @negative
  Scenario Outline: [16.10] Refuse to sign when the platform configuration is absent or not valid
    Given <variable> has the value "<value>"
    When I call CreateToken with subject "u1" and tenant "tenant-a"
    Then the call returns an empty token and an error that names "<variable>"
    And the error text does not contain a private key or a value that is not empty from the table

    Examples:
      | variable                 | value        |
      | APSO_STORAGE_SIGNING_KEY |              |
      | APSO_STORAGE_SIGNING_KEY | not-a-key    |
      | APSO_STORAGE_SIGNING_KEY | P-384 key    |
      | SERVICE_ID               |              |
      | SERVICE_ID               | stack-abc123 |
      | SERVICE_ID               | 010          |
      | APSO_ENVIRONMENT         |              |
      | APSO_ENVIRONMENT         | staging:x    |

  @api @critical @negative @security @edge-case
  Scenario: [16.11] Refuse to sign for a subject or tenant that is not valid
    When I call CreateToken with tenant "", "a/b" and a string of 129 characters separately
    Then each call returns an empty token and an error that names "TenantID"
    When I call CreateToken with subject "" and " " separately
    Then each call returns an empty token and an error that names "Subject"
