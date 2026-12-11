package controllers

import (
	"net/http"
	"strings"
	"time"

	"github.com/cloudreve/Cloudreve/v4/application/dependency"
	"github.com/cloudreve/Cloudreve/v4/inventory"
	"github.com/cloudreve/Cloudreve/v4/inventory/types"
	"github.com/cloudreve/Cloudreve/v4/pkg/plugin"
	"github.com/cloudreve/Cloudreve/v4/pkg/serializer"
	"github.com/gin-gonic/gin"
)

// PluginDiscovery returns the enabled left-bar entries for the current user.
// The process need not be running; a broken plugin is still listed.
func PluginDiscovery(c *gin.Context) {
	dep := dependency.FromContext(c)
	c.JSON(200, serializer.Response{Data: map[string]any{
		"plugins": dep.PluginManager().Discovery(),
	}})
}

// PluginAsset serves plugin UI files without authentication. The files are
// code, not data; every data call still goes through the authenticated proxy.
func PluginAsset(c *gin.Context) {
	dep := dependency.FromContext(c)
	f, name, err := dep.PluginManager().OpenAsset(c.Param("id"), strings.TrimPrefix(c.Param("filepath"), "/"))
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	defer f.Close()

	c.Header("Cache-Control", "public, max-age=300")
	http.ServeContent(c.Writer, c.Request, name, time.Time{}, f)
}

// PluginProxy forwards the request to the plugin process over its unix socket.
// The plugin sees only the path after /plugin/<id>, with the query preserved.
// Core strips browser identity headers, injects X-Cloudreve-Identity, and does
// not wrap the plugin response in the core {code,msg,data} envelope.
func PluginProxy(c *gin.Context) {
	dep := dependency.FromContext(c)
	id := c.Param("id")

	// These are the claims in X-Cloudreve-Identity for plugin UI requests. The
	// plugin guide references this block instead of duplicating the schema.
	claims := map[string]any{
		"plugin": id,
		"iat":    time.Now().Unix(),
		"exp":    time.Now().Add(5 * time.Minute).Unix(),
	}
	if user := inventory.UserFromContext(c); user != nil {
		claims["sub"] = user.ID
		claims["email"] = user.Email
		claims["nick"] = user.Nick
		if group, err := user.Edges.GroupOrErr(); err == nil {
			claims["group"] = group.ID
			claims["is_admin"] = group.Permissions.Enabled(int(types.GroupPermissionIsAdmin))
		}
	}

	path := c.Param("path")
	if path == "" {
		path = "/"
	}
	req := c.Request.Clone(c.Request.Context())
	req.URL.Path = path

	dep.PluginManager().Proxy(id, claims).ServeHTTP(c.Writer, req)
}

// AdminListPlugins lists every declared plugin, including broken and disabled
// ones.
func AdminListPlugins(c *gin.Context) {
	dep := dependency.FromContext(c)
	c.JSON(200, serializer.Response{Data: dep.PluginManager().List()})
}

// AdminUploadPlugin installs a tar/tar.gz whose manifest is at the archive
// root. Uploads land disabled unless enable=true is sent.
func AdminUploadPlugin(c *gin.Context) {
	dep := dependency.FromContext(c)
	file, _, err := c.Request.FormFile("file")
	if err != nil {
		c.JSON(200, serializer.ParamErr(c, "Plugin archive is required.", err))
		return
	}
	defer file.Close()

	state, err := dep.PluginManager().Install(c.Request.Context(), file, plugin.InstallOptions{
		Enable:    c.PostForm("enable") == "true",
		Overwrite: c.PostForm("overwrite") == "true",
	})
	if err != nil {
		c.JSON(200, serializer.ParamErr(c, "Failed to install plugin.", err))
		return
	}
	c.JSON(200, serializer.Response{Data: state})
}

type adminSetPluginEnabledService struct {
	Enabled bool `json:"enabled"`
}

// AdminSetPluginEnabled flips the persisted enable flag.
func AdminSetPluginEnabled(c *gin.Context) {
	var service adminSetPluginEnabledService
	if err := c.ShouldBindJSON(&service); err != nil {
		c.JSON(200, ErrorResponse(err))
		return
	}

	dep := dependency.FromContext(c)
	id := c.Param("id")
	if err := dep.PluginManager().SetEnabled(c.Request.Context(), id, service.Enabled); err != nil {
		c.JSON(200, serializer.ParamErr(c, "Failed to update plugin state.", err))
		return
	}
	state, _ := dep.PluginManager().Get(id)
	c.JSON(200, serializer.Response{Data: state})
}

// AdminUninstallPlugin removes content and the database record.
func AdminUninstallPlugin(c *gin.Context) {
	dep := dependency.FromContext(c)
	id := c.Param("id")
	if err := dep.PluginManager().Uninstall(c.Request.Context(), id); err != nil {
		c.JSON(200, serializer.ParamErr(c, "Failed to uninstall plugin.", err))
		return
	}
	c.JSON(200, serializer.Response{})
}
