package forgeapi

import (
	"fmt"
	"slices"
	"strings"

	"github.com/cplieger/forgeapi/v3/internal/transport"
)

// Instance is a public instance this library knows by its web base. A
// connection whose web base is one, with no APIBaseURL or that instance's own,
// skips detection and is held to its family's witness as a pinned
// [Connection.Family] is; [Codeberg] is held to Forgejo's.
type Instance int

// The Instance members.
const (
	// InstanceOther is the zero value: a connection to no known instance.
	InstanceOther Instance = iota
	// GitHubDotCom is https://github.com, its API at https://api.github.com.
	GitHubDotCom
	// GitLabDotCom is https://gitlab.com, its API at https://gitlab.com/api/v4.
	GitLabDotCom
	// Codeberg is https://codeberg.org, a Forgejo instance, its API at
	// https://codeberg.org/api/v1.
	Codeberg
)

// String returns the member's spelling: "other", "github.com", "gitlab.com"
// or "codeberg.org".
func (i Instance) String() string {
	return nameOf([]string{"other", nameGitHubDotCom, "gitlab.com", "codeberg.org"}, i)
}

var _ fmt.Stringer = Instance(0)

// knownBase is one known instance's bases, family and member.
type knownBase struct {
	web, api string
	family   Family
	instance Instance
}

// knownInstances are the instances [Instance] names, by canonical web base.
var knownInstances = [...]knownBase{
	{web: "https://github.com", api: "https://api.github.com", family: FamilyGitHub, instance: GitHubDotCom},
	{web: "https://gitlab.com", api: "https://gitlab.com/api/v4", family: FamilyGitLab, instance: GitLabDotCom},
	{web: "https://codeberg.org", api: "https://codeberg.org/api/v1", family: FamilyGitea, instance: Codeberg},
}

// knownHosts are the known instances' web and API hosts, which a proxy tunnel
// names rather than a checked address.
var knownHosts = hostsOf(knownInstances[:])

// hostsOf is the hosts of every base of instances, each once. Every base is an
// https origin, with a path at most.
func hostsOf(instances []knownBase) []string {
	var hosts []string
	for _, known := range instances {
		for _, base := range []string{known.web, known.api} {
			host, _, _ := strings.Cut(strings.TrimPrefix(base, "https://"), "/")
			if !slices.Contains(hosts, host) {
				hosts = append(hosts, host)
			}
		}
	}
	return hosts
}

// knownInstance answers the known instance conn names and pins its family on
// conn; a connection pinning another family than the instance's is refused
// [CodeConnectionInvalid]. A base that does not parse names no instance, and
// is refused where the base is checked.
func knownInstance(conn *Connection, opts []Option) (Instance, error) {
	set := resolveOptions(&Connection{}, opts...)
	web, err := transport.CanonicalBase(conn.WebBaseURL, &set)
	if err != nil {
		return InstanceOther, nil
	}
	for _, known := range knownInstances {
		if web != known.web || !sameAPI(conn.APIBaseURL, known.api, &set) {
			continue
		}
		if conn.Family != FamilyUnknown && conn.Family != known.family {
			return InstanceOther, localError(CodeConnectionInvalid, "the connection pins another family than the known instance its web base names")
		}
		conn.Family = known.family
		return known.instance, nil
	}
	return InstanceOther, nil
}

// sameAPI reports an API base left unset or naming the known instance's own.
func sameAPI(raw, known string, set *transport.Settings) bool {
	if raw == "" {
		return true
	}
	api, err := transport.CanonicalBase(raw, set)
	return err == nil && api == known
}
