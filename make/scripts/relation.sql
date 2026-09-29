SELECT DISTINCT child.relname, child_col.attname, parent.relname, parent_col.attname
FROM pg_constraint c
JOIN pg_class child ON child.oid = c.conrelid
JOIN pg_class parent ON parent.oid = c.confrelid
JOIN pg_namespace n ON n.oid = child.relnamespace
JOIN pg_attribute child_col ON child_col.attrelid = c.conrelid AND child_col.attnum = c.conkey[1]
JOIN pg_attribute parent_col ON parent_col.attrelid = c.confrelid AND parent_col.attnum = c.confkey[1]
WHERE c.contype = 'f'
  AND n.nspname = 'public'
  AND array_length(c.conkey, 1) = 1
  AND child.relname = ANY (string_to_array(:'tables', ','))
  AND parent.relname = ANY (string_to_array(:'tables', ','))
ORDER BY 1, 2;
