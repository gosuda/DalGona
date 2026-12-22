package config

import (
	"errors"
	"os"
	"path/filepath"
)

func LoadRemoteSnapshot(home, name string) (RemoteSpec, string, error) {
	cfg := Config{Home: home}
	var spec RemoteSpec
	base := readLayer(filepath.Join(home, "config.toml"))
	if base.err != nil {
		return spec, "", base.err
	}
	if base.doc != nil {
		spec = cfg.mergeRemote(spec, base.doc.Remotes[name])
	}
	settings := readLayer(filepath.Join(home, "settings.toml"))
	if settings.err != nil {
		return spec, "", settings.err
	}
	if settings.doc != nil {
		spec = cfg.mergeRemote(spec, settings.doc.Remotes[name])
	}
	return spec, digestSettings(settings.raw), nil
}

func RemoteTokenReferenced(home, tokenFile string) (bool, error) {
	cfg := Config{Home: home}
	target, err := os.Stat(tokenFile)
	if err != nil {
		return false, err
	}
	for _, name := range []string{"config.toml", "settings.toml"} {
		source := readLayer(filepath.Join(home, name))
		if source.err != nil {
			return false, source.err
		}
		if source.doc == nil {
			continue
		}
		if found, err := cfg.layerReferencesToken(source, target); err != nil || found {
			return found, err
		}
	}
	return false, nil
}

func (c *Config) layerReferencesToken(source layer, target os.FileInfo) (bool, error) {
	for _, doc := range source.doc.Remotes {
		path := c.mergeRemote(RemoteSpec{}, doc).TokenFile
		if path == "" {
			continue
		}
		saved, err := os.Stat(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		if err == nil && os.SameFile(target, saved) {
			return true, nil
		}
	}
	return false, nil
}
