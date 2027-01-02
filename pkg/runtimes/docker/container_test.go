/*
Copyright © 2020-2023 The k3d Author(s)

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in
all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
THE SOFTWARE.
*/

package docker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/docker/docker/client"
	"github.com/stretchr/testify/require"
)

func TestRemoveContainer(t *testing.T) {
	const harmless = "cleaning up container abc: removing container abc network: 1 error occurred:\n\t* rootless netns: kill network process: permission denied\n"

	tests := map[string]struct {
		removeError string // empty: the removal succeeds
		inspect     int    // status of the inspect after the removal
		wantErr     bool
	}{
		"removed":                                 {"", http.StatusNotFound, false},
		"harmless message, container gone":        {harmless, http.StatusNotFound, false},
		"harmless message, container still there": {harmless, http.StatusOK, true},
		"harmless message, state unknown":         {harmless, http.StatusInternalServerError, true},
		"other error, container gone":             {"removing volume: device busy", http.StatusNotFound, true},
		"second error next to the harmless one": {
			strings.Replace(harmless, "1 error occurred:", "2 errors occurred:\n\t* netavark: cannot remove rule", 1), http.StatusNotFound, true,
		},
		"error after the harmless one": {harmless + "removing volume: device busy", http.StatusNotFound, true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			reply := func(w http.ResponseWriter, status int, message string) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(map[string]string{"message": message})
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodDelete && tt.removeError == "":
					w.WriteHeader(http.StatusNoContent)
				case r.Method == http.MethodDelete:
					reply(w, http.StatusInternalServerError, tt.removeError)
				default:
					reply(w, tt.inspect, "inspect")
				}
			}))
			defer server.Close()

			docker, err := client.NewClientWithOpts(client.WithHost(strings.Replace(server.URL, "http://", "tcp://", 1)), client.WithVersion("1.41"))
			require.NoError(t, err)
			defer docker.Close()

			err = removeContainerWithClient(context.Background(), docker, "abc")
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
