package setup

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"testing"

	"github.com/Sunnyshinnny776/cross-ping/internal/testenv"
)

func TestEditJSONObject(t *testing.T) {
	testenv.New(t)
	for _, tc := range []struct {
		name, input, key, value, want string
	}{
		{"append", "{}", "enabled", "true", "{\n  \"enabled\": true\n}\n"},
		{"replace in place", `{"z":1, "a":{"n":-0,"p":1.0e+09}, "b":3}`, "z", "900719925474099312345",
			"{\n  \"z\": 900719925474099312345,\n  \"a\": {\n    \"n\": -0,\n    \"p\": 1.0e+09\n  },\n  \"b\": 3\n}\n"},
		{"remove", `{"z":"<&>\u2028", "b":2}`, "b", "", "{\n  \"z\": \"<&>\u2028\"\n}\n"},
		{"array", `{"a":[1e-7,null,false,{"z":"\u4e2d"}]}`, "x", "[]", "{\n  \"a\": [\n    1e-7,\n    null,\n    false,\n    {\n      \"z\": \"中\"\n    }\n  ],\n  \"x\": []\n}\n"},
		{"duplicate keys", `{"z":1,"x":2,"\u007a":7.0,"list":[[{"a":true,"b":0,"a":null}]],"o":{"v":1,"v":2}}`, "x", "false", "{\n  \"z\": 7.0,\n  \"x\": false,\n  \"list\": [\n    [\n      {\n        \"a\": null,\n        \"b\": 0\n      }\n    ]\n  ],\n  \"o\": {\n    \"v\": 2\n  }\n}\n"},
		{"absent removal", "  { \"a\" : 0 }\r\n", "z", "", "  { \"a\" : 0 }\r\n"},
		{"same value", "{ \"a\": 42 }", "a", "42", "{ \"a\": 42 }"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := []byte(tc.input)
			got, err := editJSONObject(input, func(o *orderedObject) error {
				var value jsontext.Value
				if tc.value != "" {
					value = jsontext.Value(tc.value)
				}
				o.set(tc.key, value)
				return nil
			})
			if err != nil || string(got) != tc.want || string(input) != tc.input {
				t.Fatalf("got %q, err %v, input %q", got, err, input)
			}
		})
	}
}

func TestInvalidJSONObject(t *testing.T) {
	testenv.New(t)
	for _, input := range []string{"", "[1]", `{"x": }`, `{"a":1} {}`, `{"a":1} junk`, `{"x":"` + string([]byte{255}) + `"}`} {
		t.Run(input, func(t *testing.T) {
			data := []byte(input)
			got, err := editJSONObject(data, func(*orderedObject) error {
				t.Fatal("edit called on invalid document")
				return nil
			})
			if err == nil || got != nil || string(data) != input {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}

func TestNestedJSONEdit(t *testing.T) {
	testenv.New(t)
	input := []byte("{\n  \"hooks\": {\n    \"foreign\": []\n  }\n}\n")
	update := func(src []byte, name string, value jsontext.Value) ([]byte, error) {
		return editJSONObject(src, func(o *orderedObject) error {
			inner, err := editJSONObject(o.get("hooks"), func(child *orderedObject) error {
				child.set(name, value)
				return nil
			})
			if err != nil {
				return err
			}
			o.set("hooks", inner)
			return nil
		})
	}
	installed, err := update(input, "ours", jsontext.Value(`{"on":true}`))
	if err != nil {
		t.Fatal(err)
	}
	removed, err := update(installed, "ours", nil)
	if err != nil || !bytes.Equal(removed, input) {
		t.Fatalf("round trip = %q, %v", removed, err)
	}
	for _, edit := range []func(*orderedObject) error{
		func(o *orderedObject) error { o.set("x", jsontext.Value("[")); return nil },
		func(o *orderedObject) error {
			o.set("x", jsontext.Value("true"))
			return errors.New("wrong container type")
		},
	} {
		got, err := editJSONObject(input, edit)
		if got != nil || err == nil {
			t.Fatalf("failed edit returned %q, %v", got, err)
		}
	}
}
