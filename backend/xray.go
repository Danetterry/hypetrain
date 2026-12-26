package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// An external SOCKS server is never controlled by the bundled sidecar.
func xrayDir() string {
	if env("XRAY_ADDRESS", "127.0.0.1:1080") != "xray:1080" {
		return ""
	}
	return os.Getenv("XRAY_CONFIG_DIR")
}

func xrayJSON(raw string) (string, error) {
	var cfg map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &cfg) != nil || cfg == nil {
		return "", errors.New("проверьте JSON Xray: нужен объект без комментариев")
	}
	var outbounds []struct{ Protocol string }
	if json.Unmarshal(cfg["outbounds"], &outbounds) != nil || len(outbounds) == 0 {
		return "", errors.New("добавьте непустой массив outbounds в JSON Xray")
	}
	for _, out := range outbounds {
		if strings.TrimSpace(out.Protocol) == "" {
			return "", errors.New("укажите protocol для каждого исходящего подключения Xray")
		}
	}
	// Keep only client settings. Never accept user-defined listeners, API,
	// file logging or management services in the shared container.
	for k := range cfg {
		switch k {
		case "outbounds", "routing", "dns", "policy", "observatory", "burstObservatory":
		default:
			delete(cfg, k)
		}
	}
	cfg["inbounds"] = json.RawMessage(`[{"tag":"socks","listen":"0.0.0.0","port":1080,"protocol":"socks","settings":{"auth":"noauth","udp":false}}]`)
	cfg["log"] = json.RawMessage(`{"loglevel":"none"}`)
	data, err := json.Marshal(cfg)
	return string(data), err
}

func writeXrayConfig(dir, content string) error {
	// Share only a status file for writes. The unprivileged sidecar cannot
	// replace the config or create files in the volume root.
	status := filepath.Join(dir, "status")
	if err := os.WriteFile(status, nil, 0600); err != nil {
		return err
	}
	if err := os.Chmod(status, 0666); err != nil {
		return err
	}
	return writeProxyFile(dir, "config.json", content)
}

func waitXray(ctx context.Context, dir, content string) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	for {
		select {
		case <-ctx.Done():
			return errors.New("Xray не ответил. Проверьте контейнер xray и повторите попытку")
		case <-tick.C:
			data, _ := os.ReadFile(filepath.Join(dir, "status"))
			switch strings.TrimSpace(string(data)) {
			case hash + " ok":
				return nil
			case hash + " error":
				return errors.New("Xray отклонил конфигурацию. Проверьте протоколы, ключи и маршруты")
			case "empty":
				if content == "" {
					return errors.New("вставьте JSON Xray или настройте xray/config.json на сервере")
				}
			default:
				if content == "" {
					if strings.HasSuffix(string(data), " ok\n") {
						return nil
					}
					if strings.HasSuffix(string(data), " error\n") {
						return errors.New("Xray отклонил файл xray/config.json")
					}
				}
			}
		}
	}
}
