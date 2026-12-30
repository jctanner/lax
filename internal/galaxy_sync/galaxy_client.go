package galaxy_sync

import (
	"encoding/json"
	"fmt"
	"io"

	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/jctanner/lax/internal/utils"
	"github.com/sirupsen/logrus"
)

type CachedGalaxyClient struct {
	baseUrl     string
	accessToken string
	apiPrefix   string
	cachePath   string
}

func NewCachedGalaxyClient(baseUrl, authUrl, token, apiPrefix, cachePath string) (CachedGalaxyClient, error) {
	c := CachedGalaxyClient{baseUrl: baseUrl, apiPrefix: apiPrefix, cachePath: cachePath}
	if authUrl == "" {
		return c, nil
	}
	if token == "" {
		return c, fmt.Errorf("crc-sync requires LAX_CRC_TOKEN or --token")
	}
	for _, raw := range []string{baseUrl, authUrl} {
		endpoint, err := url.Parse(raw)
		if err != nil || endpoint.Host == "" || endpoint.User != nil || endpoint.Scheme != "https" {
			return c, fmt.Errorf("authenticated sync requires HTTPS endpoints without embedded credentials")
		}
	}
	// Never replay the refresh token to a redirect target.
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.PostForm(authUrl, url.Values{
		"grant_type": {"refresh_token"}, "client_id": {"cloud-services"}, "refresh_token": {token},
	})
	if err != nil {
		return c, fmt.Errorf("authentication request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return c, fmt.Errorf("authentication failed (HTTP %d)", resp.StatusCode)
	}
	var data struct {
		Token string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil || data.Token == "" {
		return c, fmt.Errorf("authentication response missing a valid access token")
	}
	c.accessToken = data.Token
	return c, nil
}

func (c *CachedGalaxyClient) GetUrl(raw string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil || req.URL.User != nil {
		return nil, fmt.Errorf("invalid Galaxy request URL")
	}
	origin, err := url.Parse(c.baseUrl)
	if err != nil {
		return nil, fmt.Errorf("invalid Galaxy server URL")
	}
	sameOrigin := func(u *url.URL) bool { return u.Scheme == origin.Scheme && strings.EqualFold(u.Host, origin.Host) }
	if c.accessToken != "" && req.URL.Scheme != "https" {
		return nil, fmt.Errorf("authenticated sync requires HTTPS downloads")
	}
	if c.accessToken != "" && sameOrigin(req.URL) {
		req.Header.Set("Authorization", "Bearer "+c.accessToken)
	}
	client := http.Client{CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 || next.URL.User != nil || (c.accessToken != "" && next.URL.Scheme != "https") {
			return http.ErrUseLastResponse
		}
		if !sameOrigin(next.URL) {
			next.Header.Del("Authorization")
		}
		next.Header.Del("Referer")
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Galaxy request failed")
	}
	return resp, nil
}

func (c *CachedGalaxyClient) download(raw, dest, want string) error {
	if utils.IsFile(dest) {
		if want == "" {
			return nil
		}
		if got, err := utils.FileSHA256(dest); err == nil && strings.EqualFold(got, want) {
			return nil
		}
		if err := os.Remove(dest); err != nil {
			return err
		}
	}
	resp, err := c.GetUrl(raw)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("artifact download failed (HTTP %d)", resp.StatusCode)
	}
	file, err := os.CreateTemp(filepath.Dir(dest), "download-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = io.Copy(file, resp.Body)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if want != "" {
		got, err := utils.FileSHA256(file.Name())
		if err != nil {
			return err
		}
		if !strings.EqualFold(got, want) {
			return fmt.Errorf("Galaxy SHA-256 mismatch for %s", filepath.Base(dest))
		}
	}
	if err := os.Chmod(file.Name(), 0644); err != nil {
		return err
	}
	return os.Rename(file.Name(), dest)
}

// Role represents a single role in the response
type Role struct {
	ID            int               `json:"id"`
	Name          string            `json:"name"`
	GithubUser    string            `json:"github_user"`
	GithubRepo    string            `json:"github_repo"`
	GithubBranch  string            `json:"github_branch"`
	Commit        string            `json:"commit"`
	SummaryFields RoleSummaryFields `json:"summary_fields"`
}

type RoleSummaryFields struct {
	Namespace    RoleNamespace    `json:"namespace"`
	Dependencies RoleDependencies `json:"dependencies"`
	Versions     []RoleVersion    `json:"versions"`
}

type RoleNamespace struct {
	Name string `json:"name"`
}

// RolesResponse represents the API response structure
type RolesResponse struct {
	Results  []Role `json:"results"`
	Next     string `json:"next"`
	Previous string `json:"previous"`
	Count    int    `json:"count"`
}

// VersionsResponse represents the API response structure for versions
type RoleVersionsResponse struct {
	Results []RoleVersion `json:"results"`
	Next    string        `json:"next"`
}

type RoleDependencies []string
type RoleVersion struct {
	//Id int `json:"id"`
	Name        string `json:"name"`
	ReleaseDate string `json:"release_date"`
}

// GetRoles fetches all the roles from the server's base URL
func (c *CachedGalaxyClient) GetRoles(namespace string, name string, latest_only bool) ([]Role, error) {

	var allRoles []Role
	url := fmt.Sprintf("%s/api/v1/roles/?order_by=-modified", c.baseUrl)
	if namespace != "" && name != "" {
		url = url + fmt.Sprintf("&namespace=%s&name=%s", namespace, name)
	} else if namespace != "" {
		url = url + fmt.Sprintf("&namespace=%s", namespace)
	} else if name != "" {
		url = url + fmt.Sprintf("&name=%s", name)
	}

	roleCount := 0
	rolesFetched := 0

	for url != "" {
		pct := Percentage(roleCount, rolesFetched)
		fmt.Printf("%d|%d %d%%\n", roleCount, rolesFetched, pct)

		cacheFile := c.getCacheFilePath(url)

		var rolesResponse RolesResponse
		if c.isCacheFileExist(cacheFile) {
			err := c.loadFromCache(cacheFile, &rolesResponse)
			if err != nil {
				return nil, err
			}
		} else {
			err := c.fetchFromServer(url, cacheFile, &rolesResponse)
			if err != nil {
				return nil, err
			}
		}

		for _, role := range rolesResponse.Results {
			// Fetch all versions for each role if the summary has more than 10 ...
			if len(role.SummaryFields.Versions) >= 10 {
				versions, err := c.GetRoleVersions(role.ID, latest_only)
				if err != nil {
					return nil, err
				}
				role.SummaryFields.Versions = versions
				allRoles = append(allRoles, role)
			} else if len(role.SummaryFields.Versions) > 0 && latest_only {
				newVs, _ := reduceRoleVersionsToHighest(role.SummaryFields.Versions)
				role.SummaryFields.Versions = newVs
				allRoles = append(allRoles, role)
			}
		}

		roleCount = rolesResponse.Count
		allRoles = append(allRoles, rolesResponse.Results...)
		rolesFetched = len(allRoles)
		url = rolesResponse.Next

	}

	return allRoles, nil
}

// GetVersions fetches all versions for a given role ID, handling pagination and caching
func (c *CachedGalaxyClient) GetRoleVersions(roleID int, latest_only bool) ([]RoleVersion, error) {
	var allVersions []RoleVersion
	url := fmt.Sprintf("%s/api/v1/roles/%d/versions/", c.baseUrl, roleID)

	for url != "" {
		cacheFile := c.getCacheFilePath(url)

		var versionsResponse RoleVersionsResponse

		if c.isCacheFileExist(cacheFile) {
			err := c.loadVersionsFromCache(cacheFile, &versionsResponse)
			if err != nil {
				return nil, err
			}
		} else {
			err := c.fetchVersionsFromServer(url, cacheFile, &versionsResponse)
			if err != nil {
				return nil, err
			}
		}

		allVersions = append(allVersions, versionsResponse.Results...)
		url = versionsResponse.Next
	}

	if latest_only {
		/*
			//fmt.Printf("%s\n", allVersions)
			vstrings := []string{}
			for _,v := range allVersions {
				vstrings = append(vstrings, v.Name)
			}
			//fmt.Printf("%s\n",vstrings)
			highest,_ := utils.GetHighestSemver(vstrings)

			trimmedVersions := []RoleVersion{}
			for _, v := range allVersions {
				if v.Name == highest {
					trimmedVersions = append(trimmedVersions, v)
				}
			}
			return trimmedVersions, nil
		*/
		trimmedVersions, _ := reduceRoleVersionsToHighest(allVersions)
		return trimmedVersions, nil

		//panic("")
	}

	return allVersions, nil
}

// UnmarshalJSON custom unmarshaler to handle different types for dependencies field
func (d *RoleDependencies) UnmarshalJSON(data []byte) error {
	// Try to unmarshal as a slice of objects with "role" field
	var objectDependencies []struct {
		Role string `json:"role"`
	}
	if err := json.Unmarshal(data, &objectDependencies); err == nil {
		for _, dep := range objectDependencies {
			*d = append(*d, dep.Role)
		}
		return nil
	}

	// Try to unmarshal as a slice of strings
	var stringDependencies []string
	if err := json.Unmarshal(data, &stringDependencies); err == nil {
		*d = RoleDependencies(stringDependencies)
		return nil
	}

	return fmt.Errorf("dependencies field is of an unsupported type")
}

// getCacheFilePath generates the cache file path for a given URL
func (c *CachedGalaxyClient) getCacheFilePath(url string) string {
	return filepath.Join(c.cachePath, "roles", fmt.Sprintf("%x.json", hash(url)))
}

// isCacheFileExist checks if the cache file exists
func (c *CachedGalaxyClient) isCacheFileExist(path string) bool {
	if c.accessToken != "" {
		return false
	}
	_, err := os.Stat(path)
	return !os.IsNotExist(err)
}

// loadFromCache loads the response from the cache file
func (c *CachedGalaxyClient) loadFromCache(path string, response *RolesResponse) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	return json.Unmarshal(data, response)
}

func (c *CachedGalaxyClient) loadCollectionsFromCache(path string, response *CollectionResponse) error {
	fmt.Printf("read cached %s\n", path)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	return json.Unmarshal(data, response)
}

func (c *CachedGalaxyClient) loadCollectionVersionDetailFromCache(path string, response *CollectionVersionDetail) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	return json.Unmarshal(data, response)
}

func (c *CachedGalaxyClient) fetchCollectionVersionDetailsFromServer(url string, path string, response *CollectionVersionDetail) error {
	//resp, err := http.Get(url)
	resp, err := c.GetUrl(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to fetch collection version details: HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if err := json.Unmarshal(body, response); err != nil {
		return err
	}

	if c.accessToken != "" {
		return nil
	}
	return os.WriteFile(path, body, 0644)
}

func (c *CachedGalaxyClient) loadVersionsFromCache(path string, response *RoleVersionsResponse) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	return json.Unmarshal(data, response)
}

// fetchFromServer fetches the response from the server and saves it to the cache file
func (c *CachedGalaxyClient) fetchFromServer(url, cacheFile string, response *RolesResponse) error {
	//resp, err := http.Get(url)
	resp, err := c.GetUrl(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to fetch: HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if err := json.Unmarshal(body, response); err != nil {
		return err
	}

	if c.accessToken != "" {
		return nil
	}
	return os.WriteFile(cacheFile, body, 0644)
}

// fetchFromServer fetches the response from the server and saves it to the cache file
func (c *CachedGalaxyClient) fetchCollectionsFromServer(url, cacheFile string, response *CollectionResponse) error {
	//resp, err := http.Get(url)
	resp, err := c.GetUrl(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to fetch collections: HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if err := json.Unmarshal(body, response); err != nil {
		return err
	}

	if c.accessToken != "" {
		return nil
	}
	return os.WriteFile(cacheFile, body, 0644)
}

func (c *CachedGalaxyClient) fetchVersionsFromServer(url, cacheFile string, response *RoleVersionsResponse) error {
	//resp, err := http.Get(url)
	resp, err := c.GetUrl(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("failed to fetch role versions: HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if err := json.Unmarshal(body, response); err != nil {
		return err
	}

	if c.accessToken != "" {
		return nil
	}
	return os.WriteFile(cacheFile, body, 0644)
}

// hash generates a hash value for a given string (URL)
func hash(s string) uint32 {
	var h uint32
	for _, c := range s {
		h = h*31 + uint32(c)
	}
	return h
}

func Percentage(a, b int) int {
	if b == 0 {
		return 0
	}
	if a == 0 {
		return 0
	}
	return int((float64(b) / float64(a)) * 100)
}

type Collection struct {
	Href       string `json:"href"`
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	Deprecated bool   `json:"deprecated"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
}

type CollectionResponse struct {
	Meta struct {
		Count int `json:"count"`
	} `json:"meta"`
	Links struct {
		First    string `json:"first"`
		Previous string `json:"previous"`
		Next     string `json:"next"`
		Last     string `json:"last"`
	} `json:"links"`
	Data []CrossRepoCollectionIndex `json:"data"`
}

type CrossRepoCollectionIndex struct {
	Repository struct {
		Name string `json:"name"`
	} `json:"repository"`
	CollectionVersion struct {
		PulpHref    string `json:"pulp_href"`
		PulpCreated string `json:"pulp_created"`
		Namespace   string `json:"namespace"`
		Name        string `json:"name"`
		Version     string `json:"version"`
		Description string `json:"description"`
		Tags        []struct {
			Name string `json:"name"`
		} `json:"tags"`
		IsHighest bool `json:"is_highest"`
	} `json:"collection_version"`
}

type CollectionVersionDetail struct {
	Namespace struct {
		Name string `json:"name"`
	} `json:"namespace"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
	DownloadUrl string `json:"download_url"`
	MetaData    struct {
		Description string   `json:"description"`
		Tags        []string `json:"tags"`
	} `json:"metadata"`
	Artifact struct {
		FileName string `json:"filename"`
		Sha256   string `json:"sha256"`
		Size     int    `json:"size"`
	} `json:"artifact"`
}

// GetRoles fetches all the roles from the server's base URL
func (c *CachedGalaxyClient) GetCollections(namespace string, name string, latest_only bool) ([]CollectionVersionDetail, error) {

	// https://galaxy.ansible.com/api/v3/plugin/ansible/search/collection-versions/?is_deprecated=false&repository_label=!hide_from_search&is_highest=true&offset=0&limit=10&order_by=name
	// https://galaxy.ansible.com/api/v3/collectionsgeerlingguy/mac/

	//var allCollections []Collection
	var allCollectionVersionDetails []CollectionVersionDetail

	//url := fmt.Sprintf("%s/api/v3/plugin/ansible/search/collection-versions/", c.baseUrl)
	url := fmt.Sprintf("%s%s/v3/plugin/ansible/search/collection-versions/", c.baseUrl, c.apiPrefix)
	if namespace != "" && name != "" {
		url = url + fmt.Sprintf("?namespace=%s&name=%s", namespace, name)
	} else if namespace != "" {
		url = url + fmt.Sprintf("?namespace=%s", namespace)
	} else if name != "" {
		url = url + fmt.Sprintf("?name=%s", name)
	}

	if latest_only {
		if strings.Contains(url, "?") {
			url = url + "&is_highest=true"
		} else {
			url = url + "?is_highest=true"
		}
	}

	collectionCount := 0
	collectionsFetched := 0

	for url != "" {
		pct := Percentage(collectionCount, collectionsFetched)
		logrus.Infof("%d|%d %d%%\n", collectionCount, collectionsFetched, pct)

		cacheFile := c.getCacheFilePath(url)

		var collectionsResponse CollectionResponse
		if c.isCacheFileExist(cacheFile) {
			err := c.loadCollectionsFromCache(cacheFile, &collectionsResponse)
			if err != nil {
				return nil, err
			}
		} else {
			err := c.fetchCollectionsFromServer(url, cacheFile, &collectionsResponse)
			if err != nil {
				return nil, err
			}
		}

		for _, col := range collectionsResponse.Data {
			// need to get the details page to find the download url ...
			// /api/v3/plugin/ansible/content/published/collections/index/geerlingguy/mac/versions/4.0.1/
			//logrus.Infof("%v\n", col)
			detailsUrl := fmt.Sprintf(
				"%s%s/v3/plugin/ansible/content/%s/collections/index/%s/%s/versions/%s/",
				c.baseUrl,
				c.apiPrefix,
				col.Repository.Name,
				col.CollectionVersion.Namespace,
				col.CollectionVersion.Name,
				col.CollectionVersion.Version,
			)

			detailsCacheFile := c.getCacheFilePath(detailsUrl)
			var details CollectionVersionDetail

			if c.isCacheFileExist(detailsCacheFile) {
				err := c.loadCollectionVersionDetailFromCache(detailsCacheFile, &details)
				if err != nil {
					//panic("")
					return nil, err
				}
			} else {
				err := c.fetchCollectionVersionDetailsFromServer(detailsUrl, detailsCacheFile, &details)
				if err != nil {
					//panic("")
					return nil, err
				}
			}

			//detail,_ := c.fetchCollectionVersionDetail(, detailsUrl, )

			allCollectionVersionDetails = append(allCollectionVersionDetails, details)
		}

		/*
			collectionCount = collectionsResponse.Count
			allCollections = append(allCollections, collectionsResponse.Data...)
			collectionsFetched = len(allCollections)
		*/
		if collectionsResponse.Links.Next != "" {
			url = c.baseUrl + collectionsResponse.Links.Next
		} else {
			url = ""
		}

	}

	return allCollectionVersionDetails, nil
}

func reduceRoleVersionsToHighest(allVersions []RoleVersion) ([]RoleVersion, error) {
	vstrings := []string{}
	for _, v := range allVersions {
		vstrings = append(vstrings, v.Name)
	}
	//fmt.Printf("%s\n",vstrings)
	highest, _ := utils.GetHighestSemver(vstrings)

	trimmedVersions := []RoleVersion{}
	for _, v := range allVersions {
		if v.Name == highest {
			trimmedVersions = append(trimmedVersions, v)
		}
	}
	return trimmedVersions, nil
}
