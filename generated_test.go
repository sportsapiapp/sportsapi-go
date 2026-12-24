package sportsapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unicode"
)

// seen is what the test server received for one call.
type seen struct {
	method, path string
	query        map[string][]string
	body         map[string]any
}

// sampleValue is a non-zero value for a parameter field: an enum's first value, else 7 / "x" / true.
func sampleValue(t reflect.Type, p Param) reflect.Value {
	v := reflect.New(t).Elem()
	switch t.Kind() {
	case reflect.Int64:
		v.SetInt(7)
	case reflect.Float64:
		v.SetFloat(7.5)
	case reflect.Bool:
		v.SetBool(true)
	case reflect.String:
		if len(p.Enum) > 0 {
			v.SetString(p.Enum[0])
		} else {
			v.SetString("x")
		}
	case reflect.Slice:
		// A list parameter: one element.
		v = reflect.MakeSlice(t, 1, 1)
		v.Index(0).Set(sampleValue(t.Elem(), p))
	}
	return v
}

func exported(s string) string {
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// TestEveryGeneratedMethod calls every generated method with every parameter set and checks the
// request against its Operation: method, path, each query parameter and each body field.
func TestEveryGeneratedMethod(t *testing.T) {
	var mu sync.Mutex
	var last seen
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		mu.Lock()
		last = seen{method: r.Method, path: r.URL.EscapedPath(), query: r.URL.Query(), body: body}
		mu.Unlock()
		writeJSON(w, 200, `{"data":null,"meta":{"hasNextPage":false}}`)
	})
	svcs := reflect.ValueOf(c.services)
	for _, op := range Operations {
		t.Run(op.ID, func(t *testing.T) {
			svc := svcs.FieldByName(exported(op.Tag))
			if !svc.IsValid() {
				t.Fatalf("no service %s", exported(op.Tag))
			}
			for _, name := range []string{exported(op.Action), exported(op.Action) + "Pages"} {
				m := svc.MethodByName(name)
				if name != exported(op.Action) && !op.Paged {
					if m.IsValid() {
						t.Errorf("%s: a Pages method on an operation that is not paged", name)
					}
					continue
				}
				if !m.IsValid() {
					t.Fatalf("no method %s.%s", exported(op.Tag), name)
				}
				wantPath := op.Path
				args := []reflect.Value{reflect.ValueOf(context.Background())}
				mt := m.Type()
				for i := 1; i < mt.NumIn(); i++ {
					in := mt.In(i)
					if mt.IsVariadic() && i == mt.NumIn()-1 {
						in = in.Elem() // params ...*P (an operation that kept its parameterless call form): pass one
					}
					if in.Kind() == reflect.Pointer {
						params := reflect.New(in.Elem())
						for f := 0; f < in.Elem().NumField(); f++ {
							field := in.Elem().Field(f)
							p, ok := paramByField(op, field.Name)
							if !ok {
								t.Fatalf("%s: field %s matches no parameter", name, field.Name)
							}
							if name != exported(op.Action) && (p.Name == "page" || p.Name == "cursor") {
								continue // the iterator sets them itself (TestPagesFromAGivenCursorAndTwice)
							}
							ft := field.Type
							if ft.Kind() == reflect.Pointer {
								ptr := reflect.New(ft.Elem())
								ptr.Elem().Set(sampleValue(ft.Elem(), p))
								params.Elem().Field(f).Set(ptr)
							} else {
								params.Elem().Field(f).Set(sampleValue(ft, p))
							}
						}
						args = append(args, params)
						continue
					}
					args = append(args, sampleValue(in, Param{}))
				}
				for _, p := range op.Params {
					if p.In == "path" {
						v := "7"
						if p.Type == "string" {
							v = "x"
						}
						wantPath = strings.Replace(wantPath, "{"+p.Name+"}", v, 1)
					}
				}
				out := m.Call(args)
				if name == exported(op.Action) {
					if err := out[1].Interface(); err != nil {
						t.Fatalf("%s: %v", name, err)
					}
				} else {
					// iter.Seq2: run it; one page, since hasNextPage is false.
					pages := 0
					yield := reflect.MakeFunc(out[0].Type().In(0), func(in []reflect.Value) []reflect.Value {
						if err := in[1].Interface(); err != nil {
							t.Errorf("%s: %v", name, err)
						}
						pages++
						return []reflect.Value{reflect.ValueOf(true)}
					})
					out[0].Call([]reflect.Value{yield})
					if pages != 1 {
						t.Errorf("%s: %d pages, want 1", name, pages)
					}
				}
				mu.Lock()
				got := last
				mu.Unlock()
				if got.method != op.Method || got.path != wantPath {
					t.Errorf("%s: sent %s %s, want %s %s", name, got.method, got.path, op.Method, wantPath)
				}
				for _, p := range op.Params {
					switch p.In {
					case "query":
						if name != exported(op.Action) && p.Name == "cursor" {
							continue // the first page is asked by number
						}
						if _, ok := got.query[p.Name]; !ok {
							t.Errorf("%s: query parameter %s not sent", name, p.Name)
						}
					case "body":
						if _, ok := got.body[p.Name]; !ok {
							t.Errorf("%s: body field %s not sent", name, p.Name)
						}
					}
				}
			}
		})
	}
}

// paramByField finds the operation parameter a Params struct field stands for (PlayerID → playerId).
func paramByField(op Operation, field string) (Param, bool) {
	for _, p := range op.Params {
		if p.In != "path" && strings.EqualFold(strings.ReplaceAll(p.Name, "_", ""), field) {
			return p, true
		}
	}
	return Param{}, false
}
