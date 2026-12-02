package scaffold

func (p *project) mysqlArguments(names []string) []string {
	p.MySQLInstances = databaseInstances(names)
	args := make([]string, 0, len(p.MySQLInstances))
	for _, instance := range p.MySQLInstances {
		args = append(args, "mysql."+instance.Prefix+"ResourceName")
	}
	return args
}
