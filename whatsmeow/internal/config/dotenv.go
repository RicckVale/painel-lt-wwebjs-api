package config

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"strings"
)

// Load carrega o arquivo .env (ENV_PATH ou ".env") sem sobrescrever o que já está no ambiente,
// como o dotenv do Node, e devolve a Config.
func Load() (*Config, error) {
	path := os.Getenv("ENV_PATH")
	if path == "" {
		path = ".env"
	}
	if err := loadDotenv(path); err != nil {
		return nil, err
	}
	return FromEnv(os.Getenv), nil
}

func loadDotenv(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		key, value, ok := parseDotenvLine(scanner.Text())
		if !ok {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		if err := os.Setenv(key, value); err != nil {
			return err
		}
	}
	return scanner.Err()
}

// parseDotenvLine entende `CHAVE=valor`, `export CHAVE=valor`, comentários e aspas (simples, duplas e crase).
func parseDotenvLine(line string) (key, value string, ok bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false
	}
	line = strings.TrimPrefix(line, "export ")
	eq := strings.IndexByte(line, '=')
	if eq <= 0 {
		return "", "", false
	}
	key = strings.TrimSpace(line[:eq])
	value = strings.TrimSpace(line[eq+1:])
	if key == "" {
		return "", "", false
	}
	if len(value) >= 2 {
		quote := value[0]
		if quote == '"' || quote == '\'' || quote == '`' {
			if end := strings.LastIndexByte(value, quote); end > 0 {
				value = value[1:end]
				if quote == '"' {
					value = strings.ReplaceAll(value, `\n`, "\n")
					value = strings.ReplaceAll(value, `\r`, "\r")
				}
				return key, value, true
			}
		}
	}
	if hash := strings.Index(value, " #"); hash >= 0 {
		value = strings.TrimSpace(value[:hash])
	}
	return key, value, true
}
