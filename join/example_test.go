// SPDX-License-Identifier: AGPL-3.0-or-later

package join_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/airencracken/comfylib/join"
	"github.com/airencracken/comfylib/join/jointest"
)

func Example() {
	// The app reads its sign-up setting; Folkweave offers only these two.
	mode, err := join.ParseMode("requests", join.ModeInviteOnly, join.ModeInviteOnly, join.ModeRequests)
	if err != nil {
		fmt.Println("FOLKWEAVE_SIGNUP_MODE:", err)
		return
	}
	store := jointest.NewMemory() // the app's users table in real use
	requests, err := join.New(join.Config{
		Store:    store,
		Mode:     func(context.Context) (join.Mode, error) { return mode, nil },
		Hash:     jointest.Hash, // the app's bcrypt in real use
		Username: func(string) error { return nil },
		Secret:   []byte(strings.Repeat("k", 32)), // from the app's key file
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	pages, err := requests.Pages(join.PagesConfig{Prefix: "/ask", SignIn: "/login", Cookie: "folkweave",
		RateKey: func(r *http.Request) string { return r.RemoteAddr }})
	if err != nil {
		fmt.Println(err)
		return
	}
	mux := http.NewServeMux()
	mux.Handle("/ask", pages)
	mux.Handle("/ask/", pages)

	r, err := requests.Submit(context.Background(), join.Submission{Username: "bea", Password: "a long password", Confirm: "a long password", Message: "Sam's cousin"})
	fmt.Println(r.Username, r.State, err)
	waiting, _ := requests.Count(context.Background())
	fmt.Println(waiting, join.Badge(waiting) != "")
	owner := store.AddMember("olive", "olive password", true)
	fmt.Println(requests.Approve(context.Background(), r.Key(), owner))
	// Output:
	// bea pending <nil>
	// 1 true
	// <nil>
}
