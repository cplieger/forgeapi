package connect

import (
	"time"

	"github.com/cplieger/forgeapi/v3/appsetup"
)

// GitHubAppWant is what a person says about the App they want.
type GitHubAppWant struct {
	// The GitHub server, such as https://github.example; left out for github.com.
	Server string `json:"server,omitempty" max:"300"`
	// The login of the person or organisation that shall own the App. It can be
	// installed there alone, so every account needs an App of its own.
	Account string `json:"account" min:"1" max:"100"`
	// The account is an organisation. Then one of its owners presses the button.
	Organization bool `json:"organization,omitempty"`
	// The App can be installed on any account: for somebody who may not make
	// one in their organisation, and asks its owners to install this one. Not
	// every app offers it.
	AnyAccount bool `json:"any_account,omitempty"`
	// What the App shall be able to do beyond reading, in the app's own words.
	Wishes []string `json:"wishes,omitempty" max:"20"`
}

// GitHubAppByHand is an App made by hand, with the same wishes as before.
type GitHubAppByHand struct {
	GitHubAppWant
	App string `json:"app" min:"1" max:"100"`   // Its number or its client ID, from its page at GitHub.
	Key string `json:"key" min:"1" max:"20000"` // The whole content of the key file GitHub gave.
}

// GitHubAppLink is a link for the person who makes the App. It is as good as a
// key while it is open: give it to nobody else.
type GitHubAppLink struct {
	Link string     `json:"link"`
	Ends *time.Time `json:"ends,omitempty"` // Left out for a link that does not end.
}

// GitHubAppWaiting is an App that waits for a yes, without its key.
type GitHubAppWaiting struct {
	ID         string    `json:"id"`
	By         string    `json:"by"`   // Who began it.
	Ends       time.Time `json:"ends"` // Then it is dropped.
	Name       string    `json:"name"`
	Number     int64     `json:"number"`
	Server     string    `json:"server"`
	Owner      string    `json:"owner"`        // The login of the account it belongs to.
	OwnerIsOrg bool      `json:"owner_is_org"` // That account is an organisation.
	// Where its owner installs it and chooses the repositories.
	InstallLink string            `json:"install_link,omitempty"`
	Permissions map[string]string `json:"permissions"` // What it may do, as GitHub says it.
	Missing     []string          `json:"missing"`     // Asked for, but not given.
	Beyond      []string          `json:"beyond"`      // Given, but not asked for.
}

// GitHubAppList is every App that waits, the one that ends first in front.
type GitHubAppList struct {
	Items []GitHubAppWaiting `json:"items"`
}

// GitHubAppAccepted is an App the app works with from now on.
type GitHubAppAccepted struct {
	Number int64  `json:"number"`
	Server string `json:"server"`
	Owner  string `json:"owner"`
	// Where its owner installs it and chooses the repositories. Until then it
	// reaches none.
	InstallLink string `json:"install_link,omitempty"`
}

func waiting(p *appsetup.Proposal) GitHubAppWaiting {
	out := GitHubAppWaiting{
		ID: p.ID, By: p.By, Ends: p.Ends, Name: p.App.Name, Number: p.App.ID, Server: p.App.WebBaseURL,
		Owner: p.App.OwnerLogin, OwnerIsOrg: p.App.OwnerIsOrg, InstallLink: p.App.InstallURL,
		Permissions: p.App.Permissions, Missing: p.Missing, Beyond: p.Beyond,
	}
	if out.Permissions == nil {
		out.Permissions = map[string]string{}
	}
	if out.Missing == nil {
		out.Missing = []string{}
	}
	if out.Beyond == nil {
		out.Beyond = []string{}
	}
	return out
}
