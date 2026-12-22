package auto_update

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/hashicorp/go-version"

	"senhub-agent.go/internal/agent/services/logger"
)

type VersionMetadata struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func fetchVersionMetadata(
	httpClient *http.Client,
	registryUrl string,
	wantedVersion string,
) (*VersionMetadata, error) {
	formattedVersion := FormatVersionForUrl(wantedVersion)

	// All versions (including beta) use the same path format
	metadataPath := fmt.Sprintf(VERSION_METADATA_PATH, formattedVersion)

	metadataUrl, err := url.JoinPath(registryUrl, metadataPath)
	if err != nil {
		return nil, err
	}
	response, err := httpClient.Get(metadataUrl)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	// A 404 error page must not decode into an empty-but-valid
	// metadata struct (#266 adjacent).
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetching version metadata from %s: HTTP %d %s",
			metadataUrl, response.StatusCode, response.Status)
	}

	var versionMetadata VersionMetadata
	if err := json.NewDecoder(response.Body).Decode(&versionMetadata); err != nil {
		return nil, err
	}

	return &versionMetadata, nil
}

// IsBetaVersion reports whether versionStr is a beta-channel pre-release:
// the numbered "X.Y.Z-beta.N", the earlier "X.Y.Z-beta" and "X.Y.Z-betaN",
// or a numbered release candidate "X.Y.Z-rc.N". Other pre-releases (alpha,
// dev builds) are not betas.
func IsBetaVersion(versionStr string) bool {
	core, _, _ := strings.Cut(versionStr, "+")
	_, pre, found := strings.Cut(core, "-")
	if rest, ok := strings.CutPrefix(pre, "rc."); ok {
		if rest == "" {
			return false
		}
		for _, r := range rest {
			if r < '0' || r > '9' {
				return false
			}
		}
		return true
	}
	rest, ok := strings.CutPrefix(pre, "beta")
	if !found || !ok || rest == "" {
		return found && ok
	}
	rest = strings.TrimPrefix(rest, ".")
	if rest == "" {
		return false
	}
	for _, r := range rest {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func FormatVersionForUrl(versionStr string) string {
	_, err := version.NewVersion(versionStr)
	if err != nil {
		return versionStr
	}
	// Used to require a `v` prefix for versions, but this is no longer required
	// return fmt.Sprintf("v%s", versionStr)
	return versionStr
}

// getVersionList issues a GET that asks intermediaries to revalidate instead of
// serving a cached body. A freshly published release must be seen immediately:
// a stale, edge-cached version list made an include_beta agent resolve a
// same-core beta over the new stable during the post-release propagation window
// (#599).
func getVersionList(httpClient *http.Client, listUrl string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, listUrl, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Pragma", "no-cache")
	return httpClient.Do(req)
}

func fetchVersionList(
	httpClient *http.Client,
	registryUrl string,
) ([]VersionMetadata, error) {
	listUrl, err := url.JoinPath(registryUrl, VERSION_METADATA_LIST_PATH)
	if err != nil {
		return nil, err
	}
	listResponse, err := getVersionList(httpClient, listUrl)
	if err != nil {
		return nil, err
	}
	defer listResponse.Body.Close()

	// A non-200 (e.g. a 404 page from a mis-built registry URL) must not be
	// decoded as JSON: the "404 page not found" body's leading token parses as
	// a number and surfaces a cryptic "cannot unmarshal number into
	// []VersionMetadata" instead of the real HTTP error. fetchVersionMetadata
	// and fetchVersionListBeta already guard this; the stable list did not.
	if listResponse.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetching releases list from %s: HTTP %d %s",
			listUrl, listResponse.StatusCode, listResponse.Status)
	}

	var versionList []VersionMetadata
	if err = json.NewDecoder(listResponse.Body).Decode(&versionList); err != nil {
		return nil, err
	}

	return versionList, nil
}

func getBestMatchingVersion(
	wantedVersion version.Constraints,
	metadataList []VersionMetadata,
) (*VersionMetadata, error) {
	var matches []*version.Version
	for _, metadata := range metadataList {
		version, err := version.NewVersion(metadata.Version)
		if err != nil {
			continue
		}

		if wantedVersion.Check(version) {
			matches = append(matches, version)
		}
	}

	if len(matches) == 0 {
		return nil, nil
	}

	sort.Sort(version.Collection(matches))
	bestMatch := matches[len(matches)-1]
	for _, metadata := range metadataList {
		if metadata.Version == bestMatch.String() {
			return &metadata, nil
		}
	}

	return nil, fmt.Errorf("No matching version found")
}

func FetchBestMatchingVersion(
	httpClient *http.Client,
	registryUrl string,
	wantedVersion version.Constraints,
) (*VersionMetadata, error) {
	metadataList, err := fetchVersionList(httpClient, registryUrl)
	if err != nil {
		return nil, err
	}

	return getBestMatchingVersion(wantedVersion, metadataList)
}

// fetchVersionListBeta fetches the beta releases list
func fetchVersionListBeta(httpClient *http.Client, registryUrl string) ([]VersionMetadata, error) {
	listUrl, err := url.JoinPath(registryUrl, VERSION_METADATA_LIST_BETA_PATH)
	if err != nil {
		return nil, err
	}
	listResponse, err := getVersionList(httpClient, listUrl)
	if err != nil {
		return nil, err
	}
	defer listResponse.Body.Close()

	if listResponse.StatusCode != 200 {
		return nil, fmt.Errorf("beta releases endpoint returned HTTP %d", listResponse.StatusCode)
	}

	var versionList []VersionMetadata
	if err = json.NewDecoder(listResponse.Body).Decode(&versionList); err != nil {
		return nil, err
	}

	return versionList, nil
}

// FetchAllVersions returns all available versions (stable + beta if includeBeta).
// A beta-list fetch failure is non-fatal (we fall back to the stable channel) but
// must never be swallowed: the release server answers an unknown/beta path with a
// 200 HTML landing page, so a decode error here is how an include_beta agent
// silently degrades to stable-only — log it at Warn so the drift is visible (m6).
func FetchAllVersions(httpClient *http.Client, registryUrl string, includeBeta bool, log *logger.ModuleLogger) ([]VersionMetadata, error) {
	stable, err := fetchVersionList(httpClient, registryUrl)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch stable releases: %w", err)
	}

	if !includeBeta {
		return DedupeVersions(stable), nil
	}

	beta, err := fetchVersionListBeta(httpClient, registryUrl)
	if err != nil {
		if errors.Is(err, errSettingChanged) {
			return nil, err
		}
		// Beta fetch failure is non-fatal: continue with the stable channel.
		if log != nil {
			log.Warn().
				Err(err).
				Msg("Failed to fetch beta releases list; continuing with stable channel only")
		}
		return DedupeVersions(stable), nil
	}

	// Merge, dedup by version
	all := append(append([]VersionMetadata{}, stable...), beta...)
	return DedupeVersions(all), nil
}

// IsAlias reports whether the entry names a channel ("latest",
// "latest-beta") rather than a release: its name is not a version.
func (v VersionMetadata) IsAlias() bool {
	if v.Name == "" {
		return false
	}
	_, err := version.NewVersion(v.Name)
	return err != nil
}

// DedupeVersions keeps each version once, in the order it first
// appears, preferring the entry named after the release over an alias
// for the same version, so a release listed after its alias is kept.
func DedupeVersions(in []VersionMetadata) []VersionMetadata {
	type entry struct {
		meta  VersionMetadata
		alias bool
	}
	order := make([]string, 0, len(in))
	byVersion := make(map[string]entry, len(in))
	for _, v := range in {
		e, ok := byVersion[v.Version]
		if !ok {
			byVersion[v.Version] = entry{meta: v, alias: v.IsAlias()}
			order = append(order, v.Version)
			continue
		}
		if e.alias && !v.IsAlias() {
			byVersion[v.Version] = entry{meta: v, alias: false}
		}
	}
	out := make([]VersionMetadata, 0, len(order))
	for _, ver := range order {
		out = append(out, byVersion[ver].meta)
	}
	return out
}

// GetLatestVersion returns the highest version from a list.
//
// Records are selected on the version they carry, never on the name of
// the record. Each channel is published with an alias record first
// ({"latest", "0.5.3"}, {"latest-beta", "0.5.3-beta"}) whose version is
// the resolved one, and FetchAllVersions dedups by version keeping the
// first — so for the newest release the alias record is usually the ONLY
// one left. Skipping records named "latest" therefore hid the newest
// stable release entirely, while the beta alias, named "latest-beta",
// escaped the same filter and won: an include_beta host resolved
// 'latest' to its own beta forever and never moved to the stable release
// that superseded it (#730).
//
// A record that does not carry a parseable version (a server publishing
// {"latest", "latest"}) is skipped by the parse below, which is the only
// filter needed here.
func GetLatestVersion(versions []VersionMetadata) *VersionMetadata {
	var best *version.Version
	var bestMeta *VersionMetadata

	for i, v := range versions {
		parsed, err := version.NewVersion(v.Version)
		if err != nil {
			continue
		}
		if best == nil || parsed.GreaterThan(best) {
			best = parsed
			bestMeta = &versions[i]
		}
	}

	return bestMeta
}
