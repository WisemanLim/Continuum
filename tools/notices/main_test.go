package main

import (
	"errors"
	"reflect"
	"testing"
)

func TestLinkedModulesMergesTargets(t *testing.T) {
	out := map[string]string{
		"darwin/arm64":  "\nexample.com/common\nexample.com/mac\nexample.com/common\n",
		"windows/amd64": "example.com/common\r\nexample.com/win\r\n",
	}
	list := func(goos, goarch string) ([]byte, error) {
		s, ok := out[goos+"/"+goarch]
		if !ok {
			return nil, errors.New("unexpected target")
		}
		return []byte(s), nil
	}
	got, err := linkedModules([]string{"darwin/arm64", "windows/amd64"}, list)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"example.com/common": true, "example.com/mac": true, "example.com/win": true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if _, err := linkedModules([]string{"darwin/arm64", "plan9/386"}, list); err == nil {
		t.Fatal("a failing target must fail the whole run")
	}
}
