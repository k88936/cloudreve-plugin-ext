package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
)

// Plugin holds the only persisted plugin state: whether a declared plugin is
// enabled. Content and manifests live on disk.
type Plugin struct {
	ent.Schema
}

// Fields of the Plugin schema.
func (Plugin) Fields() []ent.Field {
	return []ent.Field{
		// plugin_id is the manifest id. It is the logical key; the generated
		// integer id is an internal surrogate.
		field.String("plugin_id").
			Unique().
			Immutable(),
		field.Bool("enabled").
			Default(false),
	}
}

// Edges of the Plugin schema.
func (Plugin) Edges() []ent.Edge {
	return nil
}
