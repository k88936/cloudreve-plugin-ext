package inventory

import (
	"context"

	"github.com/cloudreve/Cloudreve/v4/ent"
	entplugin "github.com/cloudreve/Cloudreve/v4/ent/plugin"
	"github.com/cloudreve/Cloudreve/v4/pkg/plugin"
)

type pluginStore struct {
	client *ent.Client
}

// NewPluginStore creates the database-backed store for plugin enable flags.
func NewPluginStore(client *ent.Client) plugin.Store {
	return &pluginStore{client: client}
}

func (s *pluginStore) List(ctx context.Context) ([]plugin.Record, error) {
	rows, err := s.client.Plugin.Query().All(ctx)
	if err != nil {
		return nil, err
	}
	records := make([]plugin.Record, 0, len(rows))
	for _, row := range rows {
		records = append(records, plugin.Record{ID: row.PluginID, Enabled: row.Enabled})
	}
	return records, nil
}

func (s *pluginStore) SetEnabled(ctx context.Context, id string, enabled bool) error {
	n, err := s.client.Plugin.Update().Where(entplugin.PluginIDEQ(id)).SetEnabled(enabled).Save(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	_, err = s.client.Plugin.Create().SetPluginID(id).SetEnabled(enabled).Save(ctx)
	return err
}

func (s *pluginStore) Delete(ctx context.Context, id string) error {
	_, err := s.client.Plugin.Delete().Where(entplugin.PluginIDEQ(id)).Exec(ctx)
	return err
}

func (s *pluginStore) UpsertDisabled(ctx context.Context, id string) error {
	exists, err := s.client.Plugin.Query().Where(entplugin.PluginIDEQ(id)).Exist(ctx)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	_, err = s.client.Plugin.Create().SetPluginID(id).SetEnabled(false).Save(ctx)
	if ent.IsConstraintError(err) {
		return nil
	}
	return err
}
