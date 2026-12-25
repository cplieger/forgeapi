package apps

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/internal/seam"
	"github.com/cplieger/go/core/masked"
)

// Manifest is the App a manifest code created and its private key.
type Manifest struct {
	// Key is the App's private key in PEM, which [ConvertManifest] holds to
	// the key rules a creds App key is built under.
	Key masked.Secret
	App App
}

// wireManifest is the conversion's answer: the App's record and its key.
// Its client_secret and webhook_secret are its row's dropped members, which
// no field may name.
type wireManifest struct {
	Key secretText `json:"pem"`
	wireApp
}

// secretText is a member masked as it is decoded, so the answer never holds
// its text in clear.
type secretText struct{ masked.Secret }

func (s *secretText) UnmarshalJSON(b []byte) error {
	var text string
	if err := json.Unmarshal(b, &text); err != nil {
		return err
	}
	s.Secret = masked.NewSecret(text)
	return nil
}

// ConvertManifest exchanges the temporary code GitHub's manifest flow
// handed back for the App it created and its private key, sending no
// credential and sent once: GitHub spends the code on its first answer, so
// a lost answer is [forgeapi.CodeOutcomeUnknown]. A spent or expired code
// answers [forgeapi.CodeGone]; a key that is not a PEM RSA private key of
// at least 2,048 bits, [forgeapi.CodeAppKeyInvalid]. The App's client
// secret and webhook secret are never decoded.
//
// Per forge:
//
//	GitHub   POST /app-manifests/{code}/conversions, sending no credential: the code in its path is the credential, sent once; on the connection's first REST request, GET /versions first, which decides the API version pin, 1 to 2 requests
//	GitLab   no route: this product carries no such verb, so the call is refused
//	Gitea    no route: this product carries no such verb, so the call is refused
//	Forgejo  no route: this product carries no such verb, so the call is refused
//
// Pools and prices, by the variant [forgeapi.Attempt.Variant] names:
//
//	apps.ConvertManifest  GitHub integration_manifest, estimate 1, 5 points, served anonymously
func ConvertManifest(ctx context.Context, c *forgeapi.Client, code masked.Secret) (_ Manifest, err error) {
	x := seam.Of(c)
	defer func() { err = x.Answer(err) }()
	if code.IsZero() || code.Reveal() == "" {
		return Manifest{}, seam.Invalid(seam.Say("the manifest code is empty"))
	}
	var w wireManifest
	a, err := x.Write(ctx, opConvertManifest, &seam.Call{
		Segments: []string{code.Reveal()}, Secrets: []masked.Secret{code}, Answers: []int{http.StatusNotFound},
	}, &w)
	switch {
	case err != nil:
		return Manifest{}, err
	case a.Status == http.StatusNotFound:
		return Manifest{}, a.Refuse(forgeapi.CodeGone, seam.Say("the manifest code is spent or has expired"))
	case w.ID < 1:
		return Manifest{}, a.Refuse(forgeapi.CodeAnswerMismatch, seam.Say("the conversion answered no App id"))
	case !seam.AppKeyValid(strconv.FormatInt(w.ID, 10), w.Key.Secret):
		return Manifest{}, a.Refuse(forgeapi.CodeAppKeyInvalid, seam.Say("the App key GitHub answered is not a PEM RSA private key of at least 2048 bits"))
	}
	return Manifest{Key: w.Key.Secret, App: app(x, &w.wireApp)}, nil
}
