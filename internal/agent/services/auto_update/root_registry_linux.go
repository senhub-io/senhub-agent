//go:build linux

package auto_update

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"senhub-agent.go/internal/agent/services/logger"
)

const rootRegistryFile = "/etc/senhub-agent-update/registry"
const rootRegistryMaxSize = 4096

type rootRegistryContent struct {
	uid           uint32
	mode          os.FileMode
	regular       bool
	parentTrusted bool
	data          []byte
	exists        bool
}

// Le fichier vit dans un dossier que seul root peut écrire (hors de /etc/senhub-agent, que l'agent possède).
// O_NOFOLLOW refuse un lien symbolique, O_NONBLOCK évite de bloquer sur un FIFO ; on fstat le descripteur
// ouvert et on NE LIT le contenu QUE si toutes les gardes passent (fichier régulier, root, non modifiable
// par d'autres, dossier parent de confiance) : on ne lit jamais un fichier non vérifié dans un process root.
var readRootRegistryVerified = func(path string) (rootRegistryContent, error) {
	parent := filepath.Dir(path)
	parentTrusted := false
	if pinfo, perr := os.Stat(parent); perr == nil {
		if pst, ok := pinfo.Sys().(*syscall.Stat_t); ok && pst.Uid == 0 && pinfo.Mode().Perm()&0o022 == 0 {
			parentTrusted = true
		}
	}

	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return rootRegistryContent{exists: false}, nil
		}
		return rootRegistryContent{}, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return rootRegistryContent{}, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return rootRegistryContent{}, fmt.Errorf("unexpected file info type")
	}

	c := rootRegistryContent{
		uid:           st.Uid,
		mode:          info.Mode().Perm(),
		regular:       info.Mode().IsRegular(),
		parentTrusted: parentTrusted,
		exists:        true,
	}

	// rejet AVANT lecture : ne lire que si toutes les gardes passent
	if c.regular && c.uid == 0 && c.mode&0o022 == 0 && c.parentTrusted {
		data, err := io.ReadAll(io.LimitReader(f, rootRegistryMaxSize+1))
		if err != nil {
			return rootRegistryContent{}, err
		}
		c.data = data
	}

	return c, nil
}

// rootConfiguredRegistry renvoie (adresse, refuse). refuse=true → l'updater doit refuser la mise à jour.
// Fichier ABSENT → ("", false) : l'adresse par défaut s'applique. Fichier PRÉSENT mais inutilisable → ("", true).
func rootConfiguredRegistry(log *logger.ModuleLogger) (string, bool) {
	c, err := readRootRegistryVerified(rootRegistryFile)
	if err != nil {
		if log != nil {
			log.Warn().Err(err).Str("path", rootRegistryFile).Msg("update registry file is present but could not be read; refusing the update")
		}
		return "", true
	}
	if !c.exists {
		return "", false
	}
	if !c.parentTrusted {
		if log != nil {
			log.Warn().Str("path", rootRegistryFile).Msg("update registry directory is not a root-owned, non-writable directory; refusing the update")
		}
		return "", true
	}
	if !c.regular {
		if log != nil {
			log.Warn().Str("path", rootRegistryFile).Msg("update registry file is not a regular file; refusing the update")
		}
		return "", true
	}
	if c.uid != 0 {
		if log != nil {
			log.Warn().Str("path", rootRegistryFile).Uint32("owner_uid", c.uid).Msg("update registry file is not owned by root; refusing the update")
		}
		return "", true
	}
	if c.mode&0o022 != 0 {
		if log != nil {
			log.Warn().Str("path", rootRegistryFile).Str("mode", c.mode.String()).Msg("update registry file is writable by group or others; refusing the update")
		}
		return "", true
	}
	if len(c.data) > rootRegistryMaxSize {
		if log != nil {
			log.Warn().Str("path", rootRegistryFile).Msg("update registry file is too large; refusing the update")
		}
		return "", true
	}

	value := strings.TrimSpace(string(c.data))
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		if log != nil {
			log.Warn().Str("path", rootRegistryFile).Msg("update registry address is not a plain https URL; refusing the update")
		}
		return "", true
	}

	if log != nil {
		log.Info().Str("path", rootRegistryFile).Str("registry", u.Redacted()).Msg("update registry taken from the root-owned registry file")
	}
	return value, false
}
