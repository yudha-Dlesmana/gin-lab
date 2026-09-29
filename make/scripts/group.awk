BEGIN { RS = "" }

/^const TableName/                    { tables = tables "\t" substr($0, 7) "\n"; next }
/(^|\n)(type [A-Za-z0-9_]+ struct|func )/ { models = models $0 "\n\n"; next }
                                      { others = others $0 "\n\n" }

END {
	printf "%s", others
	if (tables != "") printf "// Table names\nconst (\n%s)\n\n", tables
	printf "%s", models
}
