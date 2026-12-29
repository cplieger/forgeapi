package creds

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/codes"
	"github.com/cplieger/forgeapi/v3/internal/link"
	"github.com/cplieger/forgeapi/v3/internal/transport"
	"github.com/cplieger/go/core/masked"
)

// GitHub refuses an App JWT whose exp lies more than 10 minutes ahead and
// recommends an iat 60 seconds in the past, so a minute of clock skew either
// way leaves a 9-minute lifetime inside the limit:
// https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/generating-a-json-web-token-jwt-for-a-github-app
const (
	jwtBackdate = 60 * time.Second
	jwtLifetime = 9 * time.Minute
)

// minAppKeyBits is the smallest RSA modulus an AppKey accepts: GitHub issues
// 2048-bit App keys, so a smaller signer is a misconfiguration.
const minAppKeyBits = 2048

// maxAppKeyBits is the largest: a key a person pastes is signed with on every
// request, and the cost grows with the cube of its size.
const maxAppKeyBits = 4096

// maxAppKeyFile is the largest key file read, five times what a key of
// maxAppKeyBits fills.
const maxAppKeyFile = 16 << 10

const opJWT = "JWT"

// jwtHeader is every App JWT's header segment, RS256 being the one algorithm
// GitHub accepts for an App JWT.
var jwtHeader = base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))

// AppKey is one GitHub App's identity: the issuer GitHub names it by, and
// the signer holding its private key. It signs the App's JWT and nothing else,
// and no error, log line or method answers the key. It is safe for concurrent
// use where its signer is. The zero value is not usable: build one with
// [NewAppKey], [ParseAppKeyPEM] or [Custody.AppKey].
type AppKey struct {
	signer crypto.Signer
	// private is a parsed key's PKCS #1 DER where signer is nil, parsed again
	// for each signature so no field holds the key's numbers in clear.
	private masked.Secret
	// stored is where the key lies in an app's store, read again for each
	// signature, where neither of the two is set.
	stored *place
	issuer string
	app    int64
}

// appKeyRendering is every AppKey's text through fmt and slog. It names no
// issuer, since the key's identity is the caller's to log beside it.
const appKeyRendering = "creds.AppKey{[redacted]}"

// Format writes one fixed text for every verb, naming neither the issuer nor
// the key, and "<nil>" for a nil key.
func (k *AppKey) Format(f fmt.State, _ rune) {
	if k == nil {
		_, _ = f.Write([]byte("<nil>"))
		return
	}
	_, _ = f.Write([]byte(appKeyRendering))
}

// LogValue answers the same fixed text as Format.
func (k *AppKey) LogValue() slog.Value {
	if k == nil {
		return slog.StringValue("<nil>")
	}
	return slog.StringValue(appKeyRendering)
}

// NewAppKey builds the key of the App GitHub names issuer, its client ID or
// its numeric App ID, signing through signer, so a key held in a KMS or HSM
// never enters the process. It refuses with [forgeapi.CodeAppKeyInvalid] an
// issuer that is empty or holds whitespace or a non-printable character, a
// nil signer, and a signer whose public key is not RSA or is under 2048 bits,
// and with [forgeapi.CodeAppKeyTooLarge] one over 4096 bits.
func NewAppKey(issuer string, signer crypto.Signer) (*AppKey, error) {
	if err := validIssuer(issuer); err != nil {
		return nil, err
	}
	if err := validSigner(signer); err != nil {
		return nil, err
	}
	return &AppKey{signer: signer, issuer: issuer, app: appID(issuer)}, nil
}

// validSigner refuses a signer [NewAppKey] does not accept.
func validSigner(signer crypto.Signer) error {
	if nilSigner(signer) {
		return appKeyInvalid("the App key has no signer")
	}
	pub, ok := signer.Public().(*rsa.PublicKey)
	if !ok || pub == nil || pub.N == nil {
		return appKeyInvalid("the App key is not an RSA key")
	}
	if pub.N.BitLen() < minAppKeyBits {
		return appKeyInvalid("the App key's RSA modulus is under 2048 bits")
	}
	if pub.N.BitLen() > maxAppKeyBits {
		return appKeyTooLarge()
	}
	return nil
}

func appKeyTooLarge() error {
	return link.ErrorOf(transport.Local(forgeapi.CodeAppKeyTooLarge, "the App key's RSA modulus is over 4096 bits"))
}

// ParseAppKeyPEM builds the key of the App GitHub names issuer from the
// private key file GitHub issued it: one PEM block holding a PKCS #1 or PKCS #8
// RSA key. It refuses with [forgeapi.CodeAppKeyInvalid] whatever
// [NewAppKey] refuses, and PEM that is malformed, holds anything after its one
// block, or holds any other kind of key. A file over 16 KiB, which no key of
// 4096 bits fills, is refused as too large before it is parsed. No refusal quotes the input.
func ParseAppKeyPEM(issuer string, pemBytes []byte) (*AppKey, error) {
	if err := validIssuer(issuer); err != nil {
		return nil, err
	}
	if len(pemBytes) > maxAppKeyFile {
		return nil, appKeyTooLarge()
	}
	block, rest := pem.Decode(pemBytes)
	if block == nil {
		return nil, appKeyInvalid("the App key is not PEM")
	}
	if strings.TrimSpace(string(rest)) != "" {
		return nil, appKeyInvalid("the App key's PEM holds more than one block")
	}
	var key *rsa.PrivateKey
	switch block.Type {
	case "RSA PRIVATE KEY":
		parsed, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, appKeyInvalid("the App key's PKCS #1 block does not parse")
		}
		key = parsed
	case "PRIVATE KEY":
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, appKeyInvalid("the App key's PKCS #8 block does not parse")
		}
		rsaKey, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, appKeyInvalid("the App key is not an RSA key")
		}
		key = rsaKey
	default:
		return nil, appKeyInvalid("the App key's PEM block is not an RSA private key")
	}
	if err := validSigner(key); err != nil {
		return nil, err
	}
	return &AppKey{private: masked.NewSecret(string(x509.MarshalPKCS1PrivateKey(key))), issuer: issuer, app: appID(issuer)}, nil
}

// JWT answers a fresh RS256 App JWT: iss the issuer, iat 60 seconds in the
// past, exp 9 minutes ahead. It answers ctx's error where ctx has ended,
// [forgeapi.CodeAppKeyInvalid] for a key no constructor built, and a
// transient, retryable error carrying none of the signer's text where the
// signer fails. A stored key whose row is gone or was replaced answers
// [forgeapi.CodeReconnectRequired], and a store failure
// [forgeapi.CodeStoreFailed].
func (k *AppKey) JWT(ctx context.Context) (masked.Secret, error) {
	jwt, err := k.sign(ctx, opJWT)
	return jwt, signRefusal(err)
}

// sign is JWT answering its failures under op, the call its caller made, a
// stored key's as a [transport.Failure].
func (k *AppKey) sign(ctx context.Context, op string) (masked.Secret, error) {
	if err := ctx.Err(); err != nil {
		return masked.Secret{}, err
	}
	if k == nil || k.issuer == "" {
		return masked.Secret{}, appKeyInvalid("the App key was built by neither NewAppKey nor ParseAppKeyPEM")
	}
	signer, err := k.signerNow(ctx, op)
	if err != nil {
		return masked.Secret{}, err
	}
	now := time.Now()
	// A struct of two integers and a validated string always marshals.
	claims, _ := json.Marshal(jwtClaims{k.issuer, now.Add(-jwtBackdate).Unix(), now.Add(jwtLifetime).Unix()})
	signing := jwtHeader + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signing))
	sig, err := signer.Sign(rand.Reader, digest[:], crypto.SHA256)
	if err != nil {
		return masked.Secret{}, signFailed(op)
	}
	return masked.NewSecret(signing + "." + base64.RawURLEncoding.EncodeToString(sig)), nil
}

// signerNow is what signs the next JWT.
func (k *AppKey) signerNow(ctx context.Context, op string) (crypto.Signer, error) {
	switch {
	case k.signer != nil:
		return k.signer, nil
	case k.stored == nil:
		// The DER is this package's own encoding of a key it parsed.
		return x509.ParsePKCS1PrivateKey([]byte(k.private.Reveal()))
	}
	rec, err := k.stored.appRecord(ctx, op)
	if err != nil {
		return nil, err
	}
	return x509.ParsePKCS1PrivateKey([]byte(rec.AppKey.Reveal()))
}

// jwtClaims are an App JWT's claims.
type jwtClaims struct {
	Issuer    string `json:"iss"`
	IssuedAt  int64  `json:"iat"`
	ExpiresAt int64  `json:"exp"`
}

// validIssuer refuses an issuer GitHub could not read as a client ID or an
// App ID, without quoting it.
func validIssuer(issuer string) error {
	if issuer == "" {
		return appKeyInvalid("the App key's issuer is empty")
	}
	if !utf8.ValidString(issuer) {
		return appKeyInvalid("the App key's issuer is not UTF-8")
	}
	for _, r := range issuer {
		if unicode.IsSpace(r) || !unicode.IsPrint(r) {
			return appKeyInvalid("the App key's issuer holds whitespace or a non-printable character")
		}
	}
	return nil
}

func appKeyInvalid(message string) error {
	return link.ErrorOf(transport.Local(forgeapi.CodeAppKeyInvalid, message))
}

const textSignFailed = "the App key's signer could not sign the App JWT"

// signFailed carries none of the signer's own text, which is the signer's to
// report and may come from a remote KMS.
func signFailed(op string) error {
	return link.ErrorOf(&transport.Failure{
		Op: op, Family: transport.ProductGitHub, Source: true, Kind: codes.KindTransient, Retryable: true,
		Message: transport.Own(textSignFailed),
	})
}

// nilSigner reports whether signer is nil, a typed nil included: the standard
// library's keys dereference themselves in Public, so a nil *rsa.PrivateKey
// would panic there rather than be refused.
func nilSigner(signer crypto.Signer) bool {
	if signer == nil {
		return true
	}
	v := reflect.ValueOf(signer)
	switch v.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Func, reflect.Chan:
		return v.IsNil()
	default:
		return false
	}
}
