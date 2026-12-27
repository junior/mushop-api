package config_test

import (
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/junior/mushop-api/internal/config"
)

func read(settings map[string]string) (config.Config, error) {
	return config.Read(func(name string) string { return settings[name] })
}

func TestWithoutSettingsItIsAWholeShop(t *testing.T) {
	want := config.Config{Listen: "localhost:8080", OpsListen: "localhost:8081", Services: map[string]*url.URL{}, HelperRuns: 200, Serve: "shop"}
	if got, err := read(nil); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the settings are %+v, %v", got, err)
	}
}

func TestEverySettingArrives(t *testing.T) {
	secret := strings.Repeat("s", 32)
	got, err := read(map[string]string{
		"MUSHOP_LISTEN": ":1", "MUSHOP_OPS_LISTEN": ":2", "MUSHOP_PUBLIC_URL": "https://example.com", "MUSHOP_SECRET": secret,
		"MUSHOP_STOREFRONT": "http://storefront", "MUSHOP_PRODUCTS": "/products", "MUSHOP_HELPER": "http://agent/run", "MUSHOP_HELPER_RUNS": "1",
		"MUSHOP_SERVE": "cart",
	})
	want := config.Config{
		Listen: ":1", OpsListen: ":2", PublicURL: &url.URL{Scheme: "https", Host: "example.com"}, Secret: []byte(secret),
		Storefront: &url.URL{Scheme: "http", Host: "storefront"}, Services: map[string]*url.URL{}, Products: "/products",
		Helper: &url.URL{Scheme: "http", Host: "agent", Path: "/run"}, HelperRuns: 1, Serve: "cart",
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the settings are %+v, %v", got, err)
	}
}

func TestSomePartsAreServices(t *testing.T) {
	got, err := read(map[string]string{"MUSHOP_CART": "http://cart:8080/", "MUSHOP_ORDER": "https://example.com/orders/", "MUSHOP_CUSTOMER": "sample"})
	want := map[string]*url.URL{"cart": {Scheme: "http", Host: "cart:8080"}, "order": {Scheme: "https", Host: "example.com", Path: "/orders"}}
	if err != nil || !reflect.DeepEqual(got.Services, want) {
		t.Errorf("the services are %v, %v", got.Services, err)
	}
}

// Somebody may have put a password into the wrong setting.
func TestTheErrorHasEveryWrongSettingAndNoValue(t *testing.T) {
	for _, wrong := range []map[string]string{
		{
			"MUSHOP_PUBLIC_URL":  "https://example.com/purr",
			"MUSHOP_STOREFRONT":  "//purr",
			"MUSHOP_CATALOGUE":   "purr:8080",
			"MUSHOP_CART":        "http://mimi:purr@cart",
			"MUSHOP_CUSTOMER":    "http://customer?purr",
			"MUSHOP_ORDER":       "http://order#purr",
			"MUSHOP_HELPER":      "http://purr\n",
			"MUSHOP_HELPER_RUNS": "purr",
			"MUSHOP_SECRET":      "purr",
			"MUSHOP_SERVE":       "purr",
		},
		{"MUSHOP_STOREFRONT": "ftp://purr", "MUSHOP_CART": "http:///purr", "MUSHOP_HELPER_RUNS": "-1", "MUSHOP_PUBLIC_URL": "https://m\u00fcshop-purr.example"},
	} {
		_, err := read(wrong)
		text := fmt.Sprint(err)
		for name := range wrong {
			if !strings.Contains(text, name+" ") {
				t.Errorf("the error does not say that %s is wrong: %s", name, text)
			}
		}
		if strings.Contains(text, "purr") {
			t.Errorf("a value is in the error: %s", text)
		}
	}
}

// Many frameworks answer at /agent/ and send whoever asks at /agent there. The
// shop does not follow them.
func TestAnAgentIsAskedAtItsVeryAddress(t *testing.T) {
	for _, value := range []string{"http://agent", "http://agent/", "http://agent:8000/run", "http://agent:8000/run/"} {
		if got, err := read(map[string]string{"MUSHOP_HELPER": value}); err != nil || got.Helper.String() != value {
			t.Errorf("%s became %v, %v", value, got.Helper, err)
		}
	}
}

func TestTheHelperCanBeSwitchedOff(t *testing.T) {
	for value, off := range map[string]bool{"none": true, "sample": false, "": false, "http://agent": false} {
		if got, err := read(map[string]string{"MUSHOP_HELPER": value}); err != nil || got.NoHelper != off || (got.Helper != nil) != (value == "http://agent") {
			t.Errorf("with %q there is no helper: %t, an agent: %v, %v", value, got.NoHelper, got.Helper, err)
		}
	}
}

func TestTheErrorSaysWhatCanStandThere(t *testing.T) {
	for name, want := range map[string]string{
		"MUSHOP_HELPER":      "MUSHOP_HELPER must be none, sample, or an address like http://name:8080, without",
		"MUSHOP_CART":        "MUSHOP_CART must be an address like http://name:8080, without",
		"MUSHOP_HELPER_RUNS": "MUSHOP_HELPER_RUNS must be a whole number from 0 on: how many questions a day the agent gets",
	} {
		if _, err := read(map[string]string{name: "None"}); !strings.Contains(fmt.Sprint(err), want) {
			t.Errorf("the error is %v", err)
		}
	}
}

// The address is compared with the Origin that a browser sends.
func TestThePublicAddressIsWrittenAsABrowserWritesIt(t *testing.T) {
	for _, address := range []string{"https://Shop.example.com", "https://shop.example.com:443/"} {
		if got, err := read(map[string]string{"MUSHOP_PUBLIC_URL": address}); err != nil || got.PublicURL.String() != "https://shop.example.com" {
			t.Errorf("%s becomes %v, %v", address, got.PublicURL, err)
		}
	}
}
