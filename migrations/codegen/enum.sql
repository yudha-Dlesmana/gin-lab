WITH e AS (
    SELECT replace(initcap(replace(t.typname, '_', ' ')), ' ', '') AS go_type,
           e.enumlabel,
           e.enumsortorder
    FROM pg_type t
    JOIN pg_enum e ON e.enumtypid = t.oid
    JOIN pg_namespace n ON n.oid = t.typnamespace
    WHERE n.nspname = 'public'
      AND t.typname = :'enum'
)
SELECT E'// Code generated from pg_enum. DO NOT EDIT.\n\npackage model\n\n'
       || 'type ' || go_type || E' string\n\nconst (\n'
       || string_agg(E'\t' || go_type || regexp_replace(initcap(enumlabel), '[^A-Za-z0-9]', '', 'g')
                     || ' ' || go_type || ' = ' || to_json(enumlabel)::text, E'\n' ORDER BY enumsortorder)
       || E'\n)\n'
FROM e
GROUP BY go_type;
