package sake

// Super Kaseki Horider, the Japanese release of Fossil Fighters: Champions, uses the same GameSpy name (dental2ds)
// and field names, but keeps its teams in tbl_main instead of tbl_main_na.
// Only the USA game's field list has been read in full, so this table does not refuse other or missing fields.
func init() {
	table := TableDefinitions["dental2ds/tbl_main_na"]
	table.Hardened = false
	table.RequireAllFields = false
	TableDefinitions["dental2ds/tbl_main"] = table
}
