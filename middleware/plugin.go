package middleware

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/cloudreve/Cloudreve/v4/application/constants"
	"github.com/cloudreve/Cloudreve/v4/application/dependency"
	"github.com/cloudreve/Cloudreve/v4/inventory"
	"github.com/cloudreve/Cloudreve/v4/pkg/hashid"
	"github.com/cloudreve/Cloudreve/v4/pkg/serializer"
	"github.com/cloudreve/Cloudreve/v4/pkg/util"
	"github.com/gin-gonic/gin"
)

const (
	// PluginIDHeader identifies the calling plugin.
	PluginIDHeader = "X-Cloudreve-Plugin-ID"
	// PluginSecretHeader carries the per-plugin credential injected into the
	// plugin process as CLOUDREVE_PLUGIN_SECRET.
	PluginSecretHeader = "X-Cloudreve-Plugin-Secret"
	// PluginActAsHeader selects the user context for a plugin call. When it is
	// absent, the call runs as the system user.
	PluginActAsHeader = "X-Cloudreve-Act-As"

	// systemUserID is Cloudreve's protected bootstrap admin. It is guaranteed
	// to exist and to remain an active administrator.
	systemUserID = 1
)

// PluginAuthInfo is attached to requests authenticated by a plugin secret.
type PluginAuthInfo struct {
	PluginID string
	ActAs    int
	System   bool
}

type pluginAuthContext struct{}

// PluginAuthFromContext returns the plugin identity for the current request.
func PluginAuthFromContext(c *gin.Context) *PluginAuthInfo {
	info, _ := c.Request.Context().Value(pluginAuthContext{}).(*PluginAuthInfo)
	return info
}

// PluginAuth authenticates plugin-to-core calls. With no Act-As, the call runs
// as system user 1, the bootstrap administrator. Act-As selects another active
// user by numeric id or hash id; that user's group permissions still apply. The
// secret is a system credential and can act as user 1 or any active user. Plugin
// and plugin-asset paths are excluded because they are core-to-plugin routes.
func PluginAuth(dep dependency.Dep) gin.HandlerFunc {
	return func(c *gin.Context) {
		if pluginPathExcluded(c.Request.URL.Path) {
			c.Next()
			return
		}

		pluginID := strings.TrimSpace(c.GetHeader(PluginIDHeader))
		secret := strings.TrimSpace(c.GetHeader(PluginSecretHeader))
		actAsRaw := strings.TrimSpace(c.GetHeader(PluginActAsHeader))

		// Ordinary browser requests never carry plugin credentials. Ignore a
		// stray Act-As header on its own.
		if pluginID == "" && secret == "" {
			c.Next()
			return
		}

		if pluginID == "" || secret == "" {
			abortPluginAuth(c, http.StatusUnauthorized, serializer.CodeCredentialInvalid, "Invalid plugin credential")
			return
		}

		manager := dep.PluginManager()
		state, ok := manager.Get(pluginID)
		if !ok {
			abortPluginAuth(c, http.StatusUnauthorized, serializer.CodeCredentialInvalid, "Invalid plugin credential")
			return
		}
		if !state.Enabled || state.Manifest == nil {
			abortPluginAuth(c, http.StatusForbidden, serializer.CodeNoPermissionErr, "Plugin is not enabled")
			return
		}
		if !manager.VerifySecret(pluginID, secret) {
			abortPluginAuth(c, http.StatusUnauthorized, serializer.CodeCredentialInvalid, "Invalid plugin credential")
			return
		}

		targetID := systemUserID
		system := true
		if actAsRaw != "" {
			parsed, err := parseActAs(dep, actAsRaw)
			if err != nil {
				abortPluginAuth(c, http.StatusForbidden, serializer.CodeNoPermissionErr, "Invalid Act-As user")
				return
			}
			targetID = parsed
			system = false
		}

		if err := SetUserCtx(c, targetID); err != nil {
			abortPluginAuth(c, http.StatusForbidden, serializer.CodeNoPermissionErr, "Act-As user is not active")
			return
		}
		util.WithValue(c, inventory.UserIDCtx{}, targetID)
		util.WithValue(c, pluginAuthContext{}, &PluginAuthInfo{
			PluginID: pluginID,
			ActAs:    targetID,
			System:   system,
		})

		c.Next()

		dep.Logger().Info(
			"Plugin API call: plugin=%s act_as=%d system=%t method=%s path=%s status=%d",
			pluginID, targetID, system, c.Request.Method, c.Request.URL.Path, c.Writer.Status(),
		)
	}
}

func parseActAs(dep dependency.Dep, raw string) (int, error) {
	if uid, err := strconv.Atoi(raw); err == nil {
		if uid <= 0 {
			return 0, hashid.ErrTypeNotMatch
		}
		return uid, nil
	}

	uid, err := dep.HashIDEncoder().Decode(raw, hashid.UserID)
	if err != nil || uid <= 0 {
		return 0, hashid.ErrTypeNotMatch
	}
	return uid, nil
}

func pluginPathExcluded(path string) bool {
	switch {
	case path == constants.APIPrefix+"/plugin":
		return true
	case strings.HasPrefix(path, constants.APIPrefix+"/plugin/"):
		return true
	case path == constants.APIPrefix+"/plugin-assets":
		return true
	case strings.HasPrefix(path, constants.APIPrefix+"/plugin-assets/"):
		return true
	default:
		return false
	}
}

func abortPluginAuth(c *gin.Context, status, code int, msg string) {
	c.AbortWithStatusJSON(status, serializer.ErrWithDetails(c, code, msg, nil))
}
