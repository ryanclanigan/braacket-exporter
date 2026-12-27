package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestV1Export(t *testing.T) {
	h := v1Fixture(t)
	send := func(method, league, tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, v1ExportPath+"?league="+league, nil)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, league := range []string{"comelee", "comeleeammy"} {
		w := send("GET", league, "")
		tag := w.Header().Get("ETag")
		if w.Code != 200 || w.Header().Get("Content-Type") != "application/zip" || !strings.Contains(w.Header().Get("Content-Disposition"), league+".zip") || w.Header().Get("Access-Control-Allow-Origin") != "*" || tag == "" {
			t.Fatal(w.Code, w.Header())
		}
		if head := send("HEAD", league, ""); head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("ETag") != tag {
			t.Fatal("bad HEAD")
		}
		if cached := send("GET", league, tag); cached.Code != 304 || cached.Body.Len() != 0 {
			t.Fatal("expected 304")
		}
		z, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
		if err != nil {
			t.Fatal(err)
		}
		files := map[string][]byte{}
		for _, f := range z.File {
			reader, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(reader)
			reader.Close()
			if err != nil || strings.Contains(string(b), "secret-") || strings.Contains(string(b), "private") || strings.Contains(string(b), "Ignored") {
				t.Fatal(f.Name, err)
			}
			files[f.Name] = b
		}
		if len(files) != 5 {
			t.Fatal("wrong archive contents")
		}
		var manifest, rankings map[string]any
		if json.Unmarshal(files["manifest.json"], &manifest) != nil || manifest["league"] != league || manifest["version"] != 1.0 || json.Unmarshal(files["rankings.json"], &rankings) != nil {
			t.Fatal(manifest)
		}
		expected := map[string][]any{"players": v1Get(t, h, "players?league="+league, 200)["data"].([]any), "events": {}, "sets": {}}
		formats := []string{"singles"}
		if league == "comelee" {
			formats = append(formats, "doubles")
		}
		for _, format := range formats {
			for _, row := range v1Get(t, h, "events?league="+league+"&format="+format, 200)["data"].([]any) {
				event := row.(map[string]any)
				event["format"] = format
				expected["events"] = append(expected["events"], event)
				id := event["id"].(string)
				for _, s := range v1Get(t, h, "sets?league="+league+"&eventId="+id, 200)["data"].([]any) {
					s.(map[string]any)["eventId"] = id
					expected["sets"] = append(expected["sets"], s)
				}
			}
		}
		for name, want := range expected {
			data, ok := files[name+".jsonl"]
			if !ok || manifest[name] != float64(len(want)) {
				t.Fatal(name, manifest)
			}
			got := []any{}
			for _, line := range bytes.Split(data, []byte("\n")) {
				if len(line) == 0 {
					continue
				}
				var row any
				if err := json.Unmarshal(line, &row); err != nil {
					t.Fatal(err)
				}
				got = append(got, row)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%s: got %v want %v", name, got, want)
			}
		}
		if manifest["views"] != float64(len(rankings)) || league == "comelee" && len(rankings) != 4 || league == "comeleeammy" && len(rankings) != 0 {
			t.Fatal(manifest)
		}
		for view, got := range rankings {
			page := v1Get(t, h, "rankings?league="+league+"&view="+view, 200)
			if !reflect.DeepEqual(got, map[string]any{"snapshot": page["snapshot"], "data": page["data"]}) {
				t.Fatal(view)
			}
		}
	}
	for _, q := range []string{"limit=10", "offset=2", "league=comelee&league=comelee", "format=doubles"} {
		v1Get(t, h, "export.zip?"+q, 400)
	}
	v1Get(t, h, "export.zip?league=bad", 404)
}
