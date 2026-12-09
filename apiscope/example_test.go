// SPDX-License-Identifier: AGPL-3.0-or-later

package apiscope_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/airencracken/comfylib/apiscope"
)

func Example() {
	scopes := apiscope.MustDeclare(
		apiscope.Scope{Name: "read", Label: "Read", Description: "See your photos and albums."},
		apiscope.Scope{Name: "write", Label: "Change", Description: "Edit and delete photos."},
	)
	api := &apiscope.Router{Set: scopes, Prefix: "/api/v1/", Realm: "example"}
	api.HandleFunc("GET /api/v1/files", "read", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("[]"))
	})
	api.HandleFunc("DELETE /api/v1/files/{id}", "write", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	// The app's authentication middleware looks the key up and records its
	// stored scopes.
	stored := "read"
	grant, _ := scopes.Parse(stored)
	r := httptest.NewRequest(http.MethodDelete, "/api/v1/files/abc", nil)
	r = r.WithContext(apiscope.WithGrant(r.Context(), grant))

	w := httptest.NewRecorder()
	api.ServeHTTP(w, r)
	fmt.Println(w.Code, w.Header().Get("WWW-Authenticate"))
	// Output: 403 Bearer realm="example", error="insufficient_scope", scope="write"
}
