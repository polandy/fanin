package config

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const metricsEnv = "FANIN_METRICS_TOKEN"

// see SCENARIOS OB-47: metrics_token_env is optional, a secret name of its own and kept until a restart.
func TestOB47MetricsTokenEnv(t *testing.T) {
	metricsLine := "metrics_token_env: " + metricsEnv + "\n"
	t.Run("OB-47_absent_leaves_it_empty", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		eff, err := cfg.Effective("beta", fakeSecrets{})
		if err != nil {
			t.Fatal(err)
		}
		if cfg.MetricsTokenEnv != "" || eff.Daemon.MetricsToken != (SecretRef{}) {
			t.Errorf("name %q, effective %+v, want both empty", cfg.MetricsTokenEnv, eff.Daemon.MetricsToken)
		}
	})
	t.Run("OB-47_a_distinct_variable_is_a_secret_shown_by_name", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + metricsLine}))
		if !slices.Contains(cfg.SecretEnvNames(), metricsEnv) {
			t.Errorf("SecretEnvNames = %q lacks %s; child processes would inherit it", cfg.SecretEnvNames(), metricsEnv)
		}
		eff, err := cfg.Effective("beta", fakeSecrets{})
		if err != nil {
			t.Fatal(err)
		}
		if eff.Daemon.MetricsToken != (SecretRef{Env: metricsEnv, Set: true}) {
			t.Errorf("effective metrics token = %+v, want %s set", eff.Daemon.MetricsToken, metricsEnv)
		}
	})
	t.Run("OB-47_a_reload_keeps_the_old_name", func(t *testing.T) {
		old, _ := mustLoad(t, baseTree())
		next, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + metricsLine}))
		if got := KeepRestartOnly(next, old).MetricsTokenEnv; got != "" {
			t.Errorf("MetricsTokenEnv after a reload = %q, want the old empty name", got)
		}
	})
	for name, yaml := range map[string]string{
		"owner":   "metrics_token_env: FANIN_OWNER_TOKEN\n",
		"queue":   metricsLine + "queue_token_env: " + metricsEnv + "\n",
		"confirm": metricsLine + "owner_confirm_token_env: " + metricsEnv + "\n",
		"proxy": metricsLine + "trusted_proxy:\n  cidrs: [192.0.2.10/32]\n  user_header: X-User\n" +
			"  secret_header: X-Proxy-Secret\n  secret_env: " + metricsEnv + "\n",
	} {
		t.Run("OB-47_the_"+name+"_token_variable_is_refused", func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + yaml})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
			for _, w := range []string{fileFanin, "/metrics_token_env", ruleMetricsToken} {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
	t.Run("OB-47_a_lower_case_name_is_refused_by_the_schema", func(t *testing.T) {
		_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + "metrics_token_env: metrics\n"})))
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("Load = %v, want ErrInvalid", err)
		}
	})
}

// fillEnvNames sets every string field of v whose name ends in Env to a name of its own and returns the names.
func fillEnvNames(v reflect.Value, prefix string) []string {
	var names []string
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		return fillEnvNames(v.Elem(), prefix)
	case reflect.Map:
		elem := reflect.New(v.Type().Elem()).Elem()
		if names = fillEnvNames(elem, prefix); len(names) > 0 {
			v.Set(reflect.MakeMap(v.Type()))
			v.SetMapIndex(reflect.ValueOf("x").Convert(v.Type().Key()), elem)
		}
	case reflect.Slice:
		elem := reflect.New(v.Type().Elem()).Elem()
		if names = fillEnvNames(elem, prefix); len(names) > 0 {
			v.Set(reflect.Append(v, elem))
		}
	case reflect.Struct:
		for i := range v.NumField() {
			f, name := v.Type().Field(i), prefix+"_"+strings.ToUpper(v.Type().Field(i).Name)
			switch {
			case !f.IsExported():
			case f.Type.Kind() == reflect.String && strings.HasSuffix(f.Name, "Env"):
				v.Field(i).SetString(name)
				names = append(names, name)
			default:
				names = append(names, fillEnvNames(v.Field(i), name)...)
			}
		}
	default:
	}
	return names
}

// see SCENARIOS OB-49: whatever variable the config calls a secret, the metrics token shares neither its name nor value.
func TestOB49MetricsTokenIsNoOtherSecret(t *testing.T) {
	var cfg Config
	filled := fillEnvNames(reflect.ValueOf(&cfg).Elem(), "X")
	cfg.MetricsTokenEnv = metricsEnv
	names := cfg.SecretEnvNames()
	if len(names) < 8 || len(names) != len(filled) {
		t.Fatalf("SecretEnvNames has %d of the %d Env fields; add the missing secret to it: %q of %q", len(names), len(filled), names, filled)
	}
	value := strings.Repeat("v", MinMetricsTokenLen)
	for _, name := range names {
		if name == metricsEnv {
			continue
		}
		t.Run("OB-49_"+name, func(t *testing.T) {
			same := cfg
			same.MetricsTokenEnv = name
			if err := (tree{}).checkMetricsToken(same); !errors.Is(err, ErrInvalid) {
				t.Errorf("the variable %s for both = %v, want ErrInvalid", name, err)
			}
			err := cfg.MetricsToken(func(n string) string {
				if n == name || n == metricsEnv {
					return value
				}
				return ""
			}).Check()
			if !errors.Is(err, ErrMetricsTokenShared) || !strings.Contains(err.Error(), name) || strings.Contains(err.Error(), value) {
				t.Errorf("the value of %s = %v, want ErrMetricsTokenShared naming the variable and not the value", name, err)
			}
		})
	}
	if err := (tree{}).checkMetricsToken(cfg); err != nil {
		t.Errorf("a variable of its own = %v, want nil", err)
	}
	if err := cfg.MetricsToken(func(n string) string { return value + n }).Check(); err != nil {
		t.Errorf("a value of its own = %v, want nil", err)
	}
}
