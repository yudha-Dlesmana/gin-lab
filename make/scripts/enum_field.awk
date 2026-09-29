BEGIN {
	while (enums != "" && (getline row < enums) > 0) {
		split(row, f, "|")
		enum_of[f[1] SUBSEP f[2]] = camel(f[3])
	}
}

function camel(s,    parts, k, out) {
	for (k = split(s, parts, "_"); k > 0; k--) out = toupper(substr(parts[k], 1, 1)) substr(parts[k], 2) out
	return out
}

/^\tTableName[A-Za-z0-9_]* *= *"/ {
	name = $1
	sub(/^TableName/, "", name)
	table = $0
	sub(/^[^"]*"/, "", table)
	sub(/".*/, "", table)
	table_of[name] = table
}

/^type [A-Za-z0-9_]+ struct \{/ { current = $2 }
/^\}/                           { current = "" }

current != "" && /column:/ {
	column = $0
	sub(/.*column:/, "", column)
	sub(/[;"].*/, "", column)
	key = table_of[current] SUBSEP column
	if ((key in enum_of) && match($0, /^\t[A-Za-z0-9_]+[ \t]+string/))
		$0 = substr($0, 1, RLENGTH - 6) enum_of[key] substr($0, RLENGTH + 1)
}

{ print }
