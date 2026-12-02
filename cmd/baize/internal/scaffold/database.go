package scaffold

type databaseResource struct {
	Kind      string
	TypeName  string
	Instances []namedInstance
}

func (p *project) databaseArguments(spec resourceSpec, names []string) []string {
	instances := namedInstances(names)
	p.Databases = append(p.Databases, databaseResource{Kind: spec.kind, TypeName: spec.databaseType, Instances: instances})
	return namedInstanceArguments(spec.kind, instances)
}
