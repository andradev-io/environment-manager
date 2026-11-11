package configsrc

import (
	"errors"
	"os"
)

// EnvServer is the default config server URL when --server is not given.
const EnvServer = "ENVMGR_CONFIG_URL"

// ServerFromFlag returns the normalized server URL from the flag value, else
// $ENVMGR_CONFIG_URL.
func ServerFromFlag(flag string) (string, error) {
	if flag == "" {
		flag = os.Getenv(EnvServer)
	}
	if flag == "" {
		return "", errors.New("no config server: pass --server <https://host> or set $" + EnvServer)
	}
	return NormalizeServer(flag)
}
