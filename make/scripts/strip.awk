/^package /              { next }
/^\/\/ Code generated/   { next }
/^import \($/            { in_import = 1; next }
in_import && /^\)$/      { in_import = 0; next }
in_import                { next }
/^import "/              { next }
/^\/\/ .* mapped from table </ { next }
/^\/\/ TableName /       { next }
/^\/\//                  { next }
                         { print }
