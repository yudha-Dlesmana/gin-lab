BEGIN {
	while (rels != "" && (getline row < rels) > 0) {
		split(row, f, "|")
		n++
		child_table[n] = f[1]; child_col[n] = f[2]
		parent_table[n] = f[3]; parent_col[n] = f[4]
	}
}

{ line[NR] = $0 }

/^\tTableName[A-Za-z0-9_]* *= *"/ {
	name = $1
	sub(/^TableName/, "", name)
	table = $0
	sub(/^[^"]*"/, "", table)
	sub(/".*/, "", table)
	struct_of[table] = name
}

/^type [A-Za-z0-9_]+ struct \{/ { current = $2 }

current != "" && /column:/ {
	column = $0
	sub(/.*column:/, "", column)
	sub(/[;"].*/, "", column)
	field_of[current SUBSEP column] = $1
}

current != "" && /^\}/ { closing[current] = NR; current = "" }

function camel(s,    parts, k, out) {
	for (k = split(s, parts, "_"); k > 0; k--) out = toupper(substr(parts[k], 1, 1)) substr(parts[k], 2) out
	return out
}

function snake(s,    out, k, ch) {
	for (k = 1; k <= length(s); k++) {
		ch = substr(s, k, 1)
		if (k > 1 && ch ~ /[A-Z]/) out = out "_"
		out = out tolower(ch)
	}
	return out
}

END {
	for (i = 1; i <= n; i++) {
		child = struct_of[child_table[i]]
		parent = struct_of[parent_table[i]]
		fk = field_of[child SUBSEP child_col[i]]
		ref = field_of[parent SUBSEP parent_col[i]]
		if (child == "" || parent == "" || fk == "" || ref == "") continue
		gorm = "gorm:\"foreignKey:" fk ";references:" ref "\""
		extra[closing[child]] = extra[closing[child]] "\t" parent " " parent " `" gorm " json:\"" snake(parent) ",omitzero\"`\n"
		extra[closing[parent]] = extra[closing[parent]] "\t" camel(child_table[i]) " []" child " `" gorm " json:\"" child_table[i] ",omitzero\"`\n"
	}
	for (k = 1; k <= NR; k++) {
		if (k in extra) printf "\n%s", extra[k]
		print line[k]
	}
}
