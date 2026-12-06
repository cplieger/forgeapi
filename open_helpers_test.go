package forgeapi_test

import (
	"context"

	"github.com/cplieger/forgeapi/v4"
)

// pin is conn naming family, which [forgeapi.Open] builds with no I/O.
func pin(conn forgeapi.Connection, family forgeapi.Family) forgeapi.Connection {
	conn.Family = family
	return conn
}

// openFamily is [forgeapi.Open] answering beside its client the family whose
// product the client's held capabilities name, [forgeapi.FamilyUnknown] with no
// client. Detection holds the capabilities, so reading them sends nothing.
func openFamily(ctx context.Context, conn forgeapi.Connection, opts ...forgeapi.Option) (*forgeapi.Client, forgeapi.Family, error) {
	client, err := forgeapi.Open(ctx, conn, opts...)
	if err != nil {
		return nil, forgeapi.FamilyUnknown, err
	}
	caps, err := client.ConnectionCaps(ctx)
	if err != nil {
		client.Close()
		return nil, forgeapi.FamilyUnknown, err
	}
	return client, familyOf(caps.Product), nil
}

func familyOf(p forgeapi.Product) forgeapi.Family {
	switch p {
	case forgeapi.ProductGitHub:
		return forgeapi.FamilyGitHub
	case forgeapi.ProductGitLab:
		return forgeapi.FamilyGitLab
	case forgeapi.ProductGitea, forgeapi.ProductForgejo:
		return forgeapi.FamilyGitea
	case forgeapi.ProductUnknown:
	}
	return forgeapi.FamilyUnknown
}
