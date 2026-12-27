package creds_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
)

// jwtParts splits a compact JWT into its decoded header and claims and its raw
// signature, failing the test where it is not three base64url segments.
func jwtParts(t *testing.T, jwt string) (header, claims, sig []byte) {
	t.Helper()
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("the JWT has %d segments, want 3", len(parts))
	}
	decoded := make([][]byte, 3)
	for i, part := range parts {
		b, err := base64.RawURLEncoding.DecodeString(part)
		if err != nil {
			t.Fatalf("segment %d is not unpadded base64url: %v", i, err)
		}
		decoded[i] = b
	}
	return decoded[0], decoded[1], decoded[2]
}

func TestAJWTCarriesTheIssuerAndItsWindow(t *testing.T) {
	key := appPrivateKey(t)
	for _, tc := range []struct {
		parse  func() (*creds.AppKey, error)
		name   string
		issuer string
	}{
		{name: "client_ID_from_PKCS_1", issuer: "Iv23liAbCdEf012345", parse: func() (*creds.AppKey, error) {
			return creds.ParseAppKeyPEM("Iv23liAbCdEf012345", pkcs1PEM(key))
		}},
		{name: "numeric_App_ID_from_PKCS_8", issuer: "123456", parse: func() (*creds.AppKey, error) {
			return creds.ParseAppKeyPEM("123456", pkcs8PEM(t, key))
		}},
		{name: "client_ID_through_an_opaque_signer", issuer: "Iv23liAbCdEf012345", parse: func() (*creds.AppKey, error) {
			return creds.NewAppKey("Iv23liAbCdEf012345", opaqueSigner{key: key})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				k, err := tc.parse()
				if err != nil {
					t.Fatalf("Setup: building the key: %v", err)
				}
				secret, err := k.JWT(t.Context())
				if err != nil {
					t.Fatalf("JWT = %v", err)
				}
				jwt := secret.Reveal()
				header, claims, sig := jwtParts(t, jwt)
				if want := `{"alg":"RS256","typ":"JWT"}`; string(header) != want {
					t.Errorf("header = %s, want %s", header, want)
				}
				var got map[string]any
				dec := json.NewDecoder(bytes.NewReader(claims))
				dec.UseNumber()
				if err := dec.Decode(&got); err != nil {
					t.Fatalf("claims %s do not decode: %v", claims, err)
				}
				// The synctest clock starts at Unix 946684800, so iat is 60
				// seconds before it and exp 9 minutes after.
				want := map[string]any{"iat": json.Number("946684740"), "exp": json.Number("946685340"), "iss": tc.issuer}
				if len(got) != len(want) {
					t.Errorf("claims = %s, want exactly %v", claims, want)
				}
				for name, v := range want {
					if got[name] != v {
						t.Errorf("claim %s = %v, want %v", name, got[name], v)
					}
				}
				signed := jwt[:strings.LastIndexByte(jwt, '.')]
				digest := sha256.Sum256([]byte(signed))
				if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], sig); err != nil {
					t.Errorf("the signature does not verify under the App's public key: %v", err)
				}
			})
		})
	}
}

func TestAJWTPrintsNothingOfTheKey(t *testing.T) {
	key := appPrivateKey(t)
	der := x509.MarshalPKCS1PrivateKey(key)
	secrets := []string{
		key.D.String(), key.Primes[0].String(), fmt.Sprintf("%x", key.D.Bytes()),
		base64.StdEncoding.EncodeToString(der)[100:140],
	}
	parsed, err := creds.ParseAppKeyPEM("123456", pkcs1PEM(key))
	if err != nil {
		t.Fatalf("Setup: ParseAppKeyPEM = %v", err)
	}
	signing, err := creds.NewAppKey("123456", key)
	if err != nil {
		t.Fatalf("Setup: NewAppKey = %v", err)
	}
	for name, k := range map[string]*creds.AppKey{"parsed": parsed, "signer": signing} {
		t.Run(name, func(t *testing.T) {
			jwt, err := k.JWT(t.Context())
			if err != nil {
				t.Fatalf("JWT = %v", err)
			}
			var logged bytes.Buffer
			slog.New(slog.NewJSONHandler(&logged, nil)).Info("x", "key", k, "jwt", jwt)
			slog.New(slog.NewTextHandler(&logged, nil)).Info("x", "key", k, "jwt", jwt)
			printed := fmt.Sprintf("%v %+v %#v %s %v %+v %#v %s", k, k, k, k, jwt, jwt, jwt, jwt) + logged.String()
			for _, s := range append(secrets, jwt.Reveal(), strings.Split(jwt.Reveal(), ".")[2]) {
				if strings.Contains(printed, s) {
					t.Errorf("a printed key or JWT holds %q", s)
				}
			}
		})
	}
}

func TestAnAppKeyRendersOneFixedText(t *testing.T) {
	const want = "creds.AppKey{[redacted]}"
	key := appPrivateKey(t)
	parsed, err := creds.ParseAppKeyPEM("Iv23liQUAL1F13R", pkcs1PEM(key))
	if err != nil {
		t.Fatalf("Setup: ParseAppKeyPEM = %v", err)
	}
	signing, err := creds.NewAppKey("Iv23liQUAL1F13R", key)
	if err != nil {
		t.Fatalf("Setup: NewAppKey = %v", err)
	}
	for name, k := range map[string]*creds.AppKey{"parsed": parsed, "signer": signing} {
		t.Run(name, func(t *testing.T) {
			for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
				if got := fmt.Sprintf(verb, k); got != want {
					t.Errorf("Sprintf(%q) = %q, want %q", verb, got, want)
				}
			}
			if got := k.LogValue(); got.Kind() != slog.KindString || got.String() != want {
				t.Errorf("LogValue = %v, want the string %q", got, want)
			}
		})
	}
	var none *creds.AppKey
	if got := fmt.Sprintf("%v", none); got != "<nil>" {
		t.Errorf("Sprintf of a nil key = %q, want <nil>", got)
	}
	if got := none.LogValue().String(); got != "<nil>" {
		t.Errorf("LogValue of a nil key = %q, want <nil>", got)
	}
}

func TestAJWTFailsWithoutQuotingItsSigner(t *testing.T) {
	key := appPrivateKey(t)
	t.Run("an_ended_context", func(t *testing.T) {
		k, err := creds.NewAppKey("123456", key)
		if err != nil {
			t.Fatalf("Setup: NewAppKey = %v", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if jwt, err := k.JWT(ctx); !errors.Is(err, context.Canceled) || !jwt.IsZero() {
			t.Errorf("JWT under a cancelled context = %v, %v, want context.Canceled and no JWT", jwt, err)
		}
	})
	t.Run("a_failing_signer", func(t *testing.T) {
		const leak = "kms said: secret-key-material"
		k, err := creds.NewAppKey("123456", opaqueSigner{key: key, err: errors.New(leak)})
		if err != nil {
			t.Fatalf("Setup: NewAppKey = %v", err)
		}
		jwt, err := k.JWT(t.Context())
		if !jwt.IsZero() {
			t.Errorf("JWT answered a JWT beside its failure")
		}
		fe := sourceErr(t, err, "", 0)
		if fe.Kind != forgeapi.KindTransient || !fe.Retryable || fe.Family != forgeapi.FamilyGitHub {
			t.Errorf("kind %v retryable %v family %v, want transient, retryable and GitHub's", fe.Kind, fe.Retryable, fe.Family)
		}
		if strings.Contains(err.Error(), leak) {
			t.Errorf("the error %q quotes the signer's own text", err)
		}
	})
	t.Run("a_key_no_constructor_built", func(t *testing.T) {
		for name, k := range map[string]*creds.AppKey{"nil": nil, "zero": {}} {
			if jwt, err := k.JWT(t.Context()); codeOf(err) != forgeapi.CodeAppKeyInvalid || !jwt.IsZero() {
				t.Errorf("%s key: JWT = %v, %v, want %q and no JWT", name, jwt, err, forgeapi.CodeAppKeyInvalid)
			}
		}
	})
}

func TestNewAppKeyRefusals(t *testing.T) {
	key := appPrivateKey(t)
	small := smallPrivateKey(t)
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("Setup: ecdsa.GenerateKey: %v", err)
	}
	_, ed, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("Setup: ed25519.GenerateKey: %v", err)
	}
	for _, tc := range []struct {
		signer crypto.Signer
		name   string
		issuer string
	}{
		{name: "empty_issuer", issuer: "", signer: key},
		{name: "issuer_with_a_space", issuer: "Iv23 li", signer: key},
		{name: "issuer_with_a_newline", issuer: "Iv23li\n", signer: key},
		{name: "issuer_with_a_control_character", issuer: "Iv23\x00li", signer: key},
		{name: "issuer_not_UTF-8", issuer: "Iv23\xffli", signer: key},
		{name: "no_signer", issuer: "123456", signer: nil},
		{name: "a_nil_RSA_key", issuer: "123456", signer: (*rsa.PrivateKey)(nil)},
		{name: "a_nil_ECDSA_key", issuer: "123456", signer: (*ecdsa.PrivateKey)(nil)},
		{name: "a_nil_Ed25519_key", issuer: "123456", signer: ed25519.PrivateKey(nil)},
		{name: "a_1024-bit_RSA_key", issuer: "123456", signer: small},
		{name: "a_1024-bit_opaque_signer", issuer: "123456", signer: opaqueSigner{key: small}},
		{name: "an_ECDSA_key", issuer: "123456", signer: ec},
		{name: "an_Ed25519_key", issuer: "123456", signer: ed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k, err := creds.NewAppKey(tc.issuer, tc.signer)
			if k != nil {
				t.Errorf("NewAppKey answered a key beside its refusal")
			}
			if got := codeOf(err); got != forgeapi.CodeAppKeyInvalid {
				t.Errorf("NewAppKey code = %q (%v), want %q", got, err, forgeapi.CodeAppKeyInvalid)
			}
			if tc.issuer != "" && err != nil && strings.Contains(err.Error(), tc.issuer) {
				t.Errorf("the refusal %q quotes the issuer", err)
			}
		})
	}
}

func TestParseAppKeyPEMRefusals(t *testing.T) {
	key := appPrivateKey(t)
	small := smallPrivateKey(t)
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("Setup: ecdsa.GenerateKey: %v", err)
	}
	ecDER, err := x509.MarshalECPrivateKey(ec)
	if err != nil {
		t.Fatalf("Setup: marshal EC key: %v", err)
	}
	_, ed, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("Setup: ed25519.GenerateKey: %v", err)
	}
	good := pkcs1PEM(key)
	corrupt := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: []byte("not-a-der-key-but-plain-text")})
	for _, tc := range []struct {
		name   string
		issuer string
		pem    []byte
	}{
		{name: "empty_issuer", issuer: "", pem: good},
		{name: "issuer_with_a_tab", issuer: "123\t456", pem: good},
		{name: "not_PEM", issuer: "123456", pem: []byte("not-a-pem-file-but-plain-text")},
		{name: "empty", issuer: "123456", pem: nil},
		{name: "two_blocks", issuer: "123456", pem: append(bytes.Clone(good), good...)},
		{name: "a_corrupt_PKCS_1_block", issuer: "123456", pem: corrupt},
		{name: "a_corrupt_PKCS_8_block", issuer: "123456", pem: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("not-a-der-key-but-plain-text")})},
		{name: "a_public_key_block", issuer: "123456", pem: pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte("x")})},
		{name: "a_SEC_1_EC_key", issuer: "123456", pem: pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: ecDER})},
		{name: "a_PKCS_8_EC_key", issuer: "123456", pem: pkcs8PEM(t, ec)},
		{name: "a_PKCS_8_Ed25519_key", issuer: "123456", pem: pkcs8PEM(t, ed)},
		{name: "a_1024-bit_PKCS_1_key", issuer: "123456", pem: pkcs1PEM(small)},
		{name: "a_1024-bit_PKCS_8_key", issuer: "123456", pem: pkcs8PEM(t, small)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k, err := creds.ParseAppKeyPEM(tc.issuer, tc.pem)
			if k != nil {
				t.Errorf("ParseAppKeyPEM answered a key beside its refusal")
			}
			if got := codeOf(err); got != forgeapi.CodeAppKeyInvalid {
				t.Errorf("ParseAppKeyPEM code = %q (%v), want %q", got, err, forgeapi.CodeAppKeyInvalid)
			}
			if err != nil && strings.Contains(err.Error(), "plain-text") {
				t.Errorf("the refusal %q quotes the PEM input", err)
			}
		})
	}
}

// oversized is a signer whose public key has 4097 bits.
type oversized struct{ crypto.Signer }

func (oversized) Public() crypto.PublicKey {
	return &rsa.PublicKey{N: new(big.Int).Lsh(big.NewInt(1), 4096), E: 65537}
}

// largest is a signer whose public key has 4096 bits.
type largest struct{ crypto.Signer }

func (largest) Public() crypto.PublicKey {
	return &rsa.PublicKey{N: new(big.Int).Lsh(big.NewInt(1), 4095), E: 65537}
}

func TestAnAppKeyOf4096BitsIsTaken(t *testing.T) {
	if k, err := creds.NewAppKey("123456", largest{}); k == nil || err != nil {
		t.Errorf("NewAppKey with 4096 bits = %v, %v, want the key", k, err)
	}
}

func TestAnAppKeyOver4096BitsIsRefused(t *testing.T) {
	k, err := creds.NewAppKey("123456", oversized{})
	if k != nil || codeOf(err) != forgeapi.CodeAppKeyTooLarge {
		t.Errorf("NewAppKey with 4097 bits = %v, %v, want %s", k, err, forgeapi.CodeAppKeyTooLarge)
	}
	file := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: make([]byte, 16<<10)})
	if k, err := creds.ParseAppKeyPEM("123456", file); k != nil || codeOf(err) != forgeapi.CodeAppKeyTooLarge {
		t.Errorf("ParseAppKeyPEM of a file over 16 KiB = %v, %v, want %s", k, err, forgeapi.CodeAppKeyTooLarge)
	}
}
