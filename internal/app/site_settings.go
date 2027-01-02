package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"lighthouse/internal/lang"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// SettingsAPI is the version of the settings interface this Lighthouse can show.
const SettingsAPI = "2.5"

var apiVersion = regexp.MustCompile(`^\d+\.\d+$`)

// ClampSettingsAPI turns the version a coupled instance states into one both sides know;
// without a statement it is 2.1, the version before versions were exchanged.
func ClampSettingsAPI(asked string) string {
	if !apiVersion.MatchString(asked) {
		return "2.1"
	}
	if repo.CompareVersions(asked, SettingsAPI) > 0 {
		return SettingsAPI
	}
	return asked
}

// SiteSettings returns the settings forms of the prepared plugins of a site, described in the
// given version of the settings interface.
func (a *App) SiteSettings(ctx context.Context, site store.Site, actor, api string) (json.RawMessage, error) {
	return a.SiteSettingsPart(ctx, site, actor, api, SettingsPart{})
}

// SettingsPart narrows what the settings of a site are read for: Index names the plugins without
// their settings, Only reads the settings of one plugin. A site or instance that does not know
// either sends all settings.
type SettingsPart struct {
	Index bool
	Only  string
}

// SiteSettingsPart reads the settings of a site as narrowed by part.
func (a *App) SiteSettingsPart(ctx context.Context, site store.Site, actor, api string, part SettingsPart) (json.RawMessage, error) {
	api = fileAPI(site, api)
	if site.RemoteID != 0 {
		ri, err := a.remoteOf(site)
		if err != nil {
			return nil, err
		}
		q := url.Values{"api": {api}}
		if part.Index {
			q.Set("index", "1")
		}
		if part.Only != "" {
			q.Set("plugin", part.Only)
		}
		var out json.RawMessage
		err = a.remoteCall(ctx, ri, http.MethodGet, "/sites/"+site.RemoteSiteID+"/settings?"+q.Encode(), nil, &out, actor)
		return out, err
	}
	args := map[string]any{"api": api}
	if part.Index {
		args["index"] = true
	}
	if part.Only != "" {
		args["only"] = part.Only
	}
	data, err := a.SendCommand(ctx, site, "settings.list", args, actor, 30*time.Second)
	if err == nil && len(data) > maxSettingsSize {
		// The forms come from the site; the interface limits them, a site taken over might not.
		return nil, &CommandError{"BAD_RESPONSE", "@command.settings_too_big"}
	}
	if err == nil {
		a.noteHiddenTechUser(site, data)
	}
	return data, err
}

// noteHiddenTechUser keeps what this instance knows about the hidden technical user in step
// with the site, where the switch can be changed as a setting of the connector.
func (a *App) noteHiddenTechUser(site store.Site, data json.RawMessage) {
	var list struct {
		Providers []struct {
			Slug   string `json:"slug"`
			Fields []struct {
				Key   string `json:"key"`
				Value any    `json:"value"`
			} `json:"fields"`
		} `json:"providers"`
	}
	if json.Unmarshal(data, &list) != nil {
		return
	}
	for _, p := range list.Providers {
		if p.Slug != "lighthouse-connector" {
			continue
		}
		for _, f := range p.Fields {
			if hidden, ok := f.Value.(bool); ok && f.Key == "hide_tech_user" && hidden != site.HideTechUser {
				a.Store.SetHideTechUser(site.ID, hidden)
			}
		}
	}
}

// maxSettingsSize bounds the settings forms a site may send.
const maxSettingsSize = 2 << 20

// SaveSiteSettings changes settings of a prepared plugin on a site.
// The values are saved in the form of the version they were read in.
func (a *App) SaveSiteSettings(ctx context.Context, site store.Site, slug string, values map[string]any, baseHash, actor, api string) (json.RawMessage, error) {
	api = fileAPI(site, api)
	if site.RemoteID != 0 {
		ri, err := a.remoteOf(site)
		if err != nil {
			return nil, err
		}
		var out json.RawMessage
		err = a.remoteCall(ctx, ri, http.MethodPut, "/sites/"+site.RemoteSiteID+"/settings/"+url.PathEscape(slug), map[string]any{"values": values, "base_hash": baseHash, "api": api}, &out, actor)
		return out, err
	}
	data, err := a.SendCommand(ctx, site, "settings.set", map[string]any{"slug": slug, "values": values, "base_hash": baseHash, "api": api}, actor, 30*time.Second)
	if err == nil && site.Mode != "pull" && touchesComments(slug, values) {
		// The overview of the comments shows at once what the change did.
		a.RefreshSite(ctx, site, actor)
	}
	return data, err
}

// SettingsOptions loads the choices of a field whose choices are loaded on demand, for the
// search text typed so far. Nothing of it is stored or logged.
func (a *App) SettingsOptions(ctx context.Context, site store.Site, slug, field, column, query, actor, api string) (json.RawMessage, error) {
	if len([]rune(query)) > 120 {
		query = string([]rune(query)[:120])
	}
	if site.RemoteID != 0 {
		ri, err := a.remoteOf(site)
		if err != nil {
			return nil, err
		}
		var out json.RawMessage
		err = a.remoteCall(ctx, ri, http.MethodPost, "/sites/"+site.RemoteSiteID+"/settings/"+url.PathEscape(slug)+"/options",
			map[string]any{"field": field, "column": column, "query": query, "api": api}, &out, actor)
		if unknownEndpoint(err) {
			return nil, FailP(http.StatusConflict, "REMOTE_TOO_OLD", "errors.remote_too_old", lang.Params{"name": ri.Name, "version": "0.33"})
		}
		return out, err
	}
	data, err := a.SendCommand(ctx, site, "settings.options", map[string]any{"slug": slug, "field": field, "column": column, "query": query, "api": api}, actor, 20*time.Second)
	if err == nil && len(data) > maxSettingsSize {
		return nil, &CommandError{"BAD_RESPONSE", "@command.too_many_choices"}
	}
	return data, err
}

// MaxSettingsFile bounds a file an action takes or hands out.
const MaxSettingsFile = 2 << 20

// settingsFileTypes are the data formats files are exchanged in with a site. Nothing a browser
// or a system would run is among them.
var settingsFileTypes = map[string]bool{"json": true, "xml": true, "csv": true, "txt": true, "yml": true, "yaml": true, "ini": true, "zip": true}

// SettingsFile is a file that travels with an action of a prepared plugin: to the site for an
// import, from the site for an export. Lighthouse passes it on and never stores or shows it.
type SettingsFile struct {
	Name string `json:"name"`
	Size int    `json:"size"`
	Data string `json:"data"` // base64
}

var unsafeFileChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// clean checks a file on its way through Lighthouse and gives it a harmless name: the content
// has to be valid base64 within the limit, the name ends in one of the data formats.
func (f SettingsFile) clean() (SettingsFile, bool) {
	raw, err := base64.StdEncoding.DecodeString(f.Data)
	if err != nil || len(raw) > MaxSettingsFile {
		return SettingsFile{}, false
	}
	name := f.Name
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Trim(unsafeFileChars.ReplaceAllString(name, "-"), ".-")
	dot := strings.LastIndex(name, ".")
	if dot <= 0 || !settingsFileTypes[strings.ToLower(name[dot+1:])] {
		return SettingsFile{}, false
	}
	if len(name) > 100 {
		name = name[len(name)-100:]
	}
	return SettingsFile{Name: name, Size: len(raw), Data: f.Data}, true
}

// fileAPI is the interface version for a site: files travel inside the command and its answer,
// which a site that only polls does not give; it is asked as a Lighthouse that exchanges none.
func fileAPI(site store.Site, api string) string {
	if site.Mode == "pull" && repo.CompareVersions(api, "2.4") > 0 {
		return "2.4"
	}
	return api
}

// SettingsAction runs an action field of a prepared plugin on a site: nothing of the form is
// saved, the site answers with a message and the form as it is afterwards. An action can take
// a file and hand one out (interface 2.5).
func (a *App) SettingsAction(ctx context.Context, site store.Site, slug, field string, file *SettingsFile, actor, api string) (json.RawMessage, error) {
	args := map[string]any{"field": field, "api": fileAPI(site, api)}
	if file != nil {
		sent, ok := file.clean()
		if !ok || site.Mode == "pull" {
			return nil, InvalidP("errors.settings_file", lang.Params{"types": settingsFileList(), "size": MaxSettingsFile >> 20})
		}
		args["file"] = map[string]any{"name": sent.Name, "data": sent.Data}
	}
	if site.RemoteID != 0 {
		ri, err := a.remoteOf(site)
		if err != nil {
			return nil, err
		}
		var out json.RawMessage
		err = a.remoteCall(ctx, ri, http.MethodPost, "/sites/"+site.RemoteSiteID+"/settings/"+url.PathEscape(slug)+"/action", args, &out, actor)
		if unknownEndpoint(err) {
			return nil, FailP(http.StatusConflict, "REMOTE_TOO_OLD", "errors.remote_too_old", lang.Params{"name": ri.Name, "version": "0.46"})
		}
		if err != nil {
			return nil, err
		}
		return checkedFile(out)
	}
	args["slug"] = slug
	data, err := a.SendCommand(ctx, site, "settings.action", args, actor, 2*time.Minute)
	if err != nil {
		return data, err
	}
	return checkedFile(data)
}

// settingsFileList names the data formats for a message.
func settingsFileList() string {
	names := make([]string, 0, len(settingsFileTypes))
	for name := range settingsFileTypes {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// checkedFile is the answer of an action with the file it hands out checked and renamed. The
// answer comes from the site: a file that is no data format, too large or broken is refused,
// and the form around it keeps its limit.
func checkedFile(data json.RawMessage) (json.RawMessage, error) {
	var answer map[string]json.RawMessage
	if json.Unmarshal(data, &answer) != nil {
		if len(data) > maxSettingsSize {
			return nil, &CommandError{"BAD_RESPONSE", "@command.settings_too_big"}
		}
		return data, nil
	}
	raw, has := answer["file"]
	delete(answer, "file")
	form, _ := json.Marshal(answer)
	if len(form) > maxSettingsSize {
		return nil, &CommandError{"BAD_RESPONSE", "@command.settings_too_big"}
	}
	if !has {
		return data, nil
	}
	var file SettingsFile
	json.Unmarshal(raw, &file)
	file, ok := file.clean()
	if !ok {
		return nil, &CommandError{"BAD_RESPONSE", "@command.settings_file_refused"}
	}
	answer["file"], _ = json.Marshal(file)
	out, _ := json.Marshal(answer)
	return out, nil
}
