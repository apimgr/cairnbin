package database

import (
	"fmt"
	"regexp"
	"strings"
)

// normalizeDriver maps configuration aliases to database/sql driver names.
func normalizeDriver(driver string) string {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "", "sqlite", "sqlite2", "sqlite3":
		return "sqlite"
	case "libsql", "turso":
		return "libsql"
	case "postgres", "pgsql", "postgresql", "pgx":
		return "pgx"
	case "mysql", "mariadb":
		return "mysql"
	case "mssql", "sqlserver":
		return "sqlserver"
	default:
		return ""
	}
}

func isRemoteDriver(driver string) bool {
	switch normalizeDriver(driver) {
	case "libsql", "pgx", "mysql", "sqlserver":
		return true
	default:
		return false
	}
}

// IsRemoteDriver reports whether a driver connects to a database server.
func IsRemoteDriver(driver string) bool { return isRemoteDriver(driver) }

func bindParameters(query, driver string) string {
	driver = normalizeDriver(driver)
	if driver != "pgx" && driver != "sqlserver" {
		return query
	}
	var out strings.Builder
	out.Grow(len(query) + 16)
	index := 0
	for i := 0; i < len(query); i++ {
		if query[i] == '\'' || query[i] == '"' || query[i] == '`' || query[i] == '[' {
			start := i
			close := query[i]
			if close == '[' {
				close = ']'
			}
			i++
			for i < len(query) {
				if query[i] == close {
					if i+1 < len(query) && query[i+1] == close {
						i++
						continue
					}
					break
				}
				i++
			}
			end := i
			if end >= len(query) {
				end = len(query) - 1
			}
			out.WriteString(query[start : end+1])
			continue
		}
		if i+1 < len(query) && query[i:i+2] == "--" {
			start := i
			for i+1 < len(query) && query[i+1] != '\n' {
				i++
			}
			out.WriteString(query[start : i+1])
			continue
		}
		if i+1 < len(query) && query[i:i+2] == "/*" {
			start := i
			i += 2
			for i+1 < len(query) && query[i:i+2] != "*/" {
				i++
			}
			if i+1 < len(query) {
				i++
			}
			out.WriteString(query[start : i+1])
			continue
		}
		if query[i] == '?' {
			index++
			if driver == "pgx" {
				fmt.Fprintf(&out, "$%d", index)
			} else {
				fmt.Fprintf(&out, "@p%d", index)
			}
			continue
		}
		out.WriteByte(query[i])
	}
	return out.String()
}

var sqliteAutoID = regexp.MustCompile(`(?i)INTEGER\s+PRIMARY\s+KEY\s+AUTOINCREMENT`)
var createTable = regexp.MustCompile(`(?is)^\s*CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z0-9_]+)\s*(\(.*\))\s*$`)
var createIndex = regexp.MustCompile(`(?is)^\s*CREATE\s+(UNIQUE\s+)?INDEX\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z0-9_]+)\s+ON\s+([a-zA-Z0-9_]+)(.*)$`)
var addColumn = regexp.MustCompile(`(?is)^\s*ALTER\s+TABLE\s+([a-zA-Z0-9_]+)\s+ADD\s+COLUMN\s+([a-zA-Z0-9_]+)\s+(.+)$`)
var insertIgnore = regexp.MustCompile(`(?is)^\s*INSERT\s+OR\s+IGNORE\s+INTO\s+([a-zA-Z0-9_]+)\s*\((.*?)\)\s*VALUES\s*\((.*)\)\s*$`)
var insertUpsert = regexp.MustCompile(`(?is)^\s*INSERT\s+INTO\s+([a-zA-Z0-9_]+)\s*\((.*?)\)\s*VALUES\s*\((.*?)\)\s*ON\s+CONFLICT\s*\((.*?)\)\s*DO\s+UPDATE\s+SET\s*(.+)$`)
var insertDoNothing = regexp.MustCompile(`(?is)^\s*INSERT\s+INTO\s+([a-zA-Z0-9_]+)\s*\((.*?)\)\s*VALUES\s*\((.*?)\)\s*ON\s+CONFLICT\s*\((.*?)\)\s*DO\s+NOTHING\s*$`)
var strftimeColumn = regexp.MustCompile(`(?i)strftime\('%s',\s*([a-zA-Z_][a-zA-Z0-9_]*)\)`)
var sqliteTypeofText = regexp.MustCompile(`(?i)typeof\(([a-zA-Z_][a-zA-Z0-9_]*)\)\s*=\s*'text'`)
var mysqlTextDefault = regexp.MustCompile(`(?i)\bTEXT(\s+NOT NULL)?\s+DEFAULT\s+('(?:''|[^'])*')`)
var textTypeDeclaration = regexp.MustCompile(`(?i)^(?:NOT\b|PRIMARY\b|UNIQUE\b|DEFAULT\b|,|\)|$)`)
var mysqlBoundedTextColumn = regexp.MustCompile(`(?i)\b(id|owner_id|public_id|token_hash|token_prefix|token_suffix|resource_type|resource_id|tracking_id|nonce|key|task_id|ip|actor_ip|filename|fingerprint|name|target_type|target_id|category|status)\s+TEXT\b`)
var mssqlBoundedTextColumn = regexp.MustCompile(`(?i)\b(id|owner_id|public_id|token_hash|token_prefix|token_suffix|tracking_id|nonce|key|task_id|ip|actor_ip|filename|fingerprint|category|status)\s+NVARCHAR\(MAX\)`)
var mssqlCompositeTextColumn = regexp.MustCompile(`(?i)\b(name|resource_type|resource_id|target_type|target_id)\s+NVARCHAR\(MAX\)`)
var mssqlLimitOffset = regexp.MustCompile(`(?is)\s+LIMIT\s+(\?)\s+OFFSET\s+(\?)\s*$`)
var mssqlLimitOnly = regexp.MustCompile(`(?is)\s+LIMIT\s+(\?|[0-9]+)\s*$`)
var mssqlRowIDBatchDelete = regexp.MustCompile(`(?is)^\s*DELETE\s+FROM\s+([a-zA-Z0-9_]+)\s+WHERE\s+rowid\s+IN\s*\(\s*SELECT\s+rowid\s+FROM\s+([a-zA-Z0-9_]+)\s+WHERE\s+(.*?)\s+LIMIT\s+([0-9]+)\s*\)\s*;?\s*$`)

func adaptColumnAddition(statement, driver string) string {
	driver = normalizeDriver(driver)
	match := addColumn.FindStringSubmatch(statement)
	if match == nil {
		return adaptSQLDialect(statement, driver)
	}
	table, column, definition := match[1], match[2], adaptSQLDialect(match[3], driver)
	switch driver {
	case "pgx":
		return fmt.Sprintf("ALTER TABLE %s ADD COLUMN IF NOT EXISTS %s %s", table, column, definition)
	case "sqlserver":
		table = databaseObjectName(table, driver)
		return fmt.Sprintf("IF COL_LENGTH(N'dbo.%s', N'%s') IS NULL ALTER TABLE dbo.%s ADD %s %s", table, column, table, column, definition)
	default:
		return fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, definition)
	}
}

func adaptSchemaStatement(statement, driver string) string {
	driver = normalizeDriver(driver)
	if driver == "sqlite" || driver == "libsql" {
		return statement
	}
	statement = adaptSQLDialect(statement, driver)
	if driver == "sqlserver" {
		if match := createTable.FindStringSubmatch(statement); match != nil {
			table := databaseObjectName(match[1], driver)
			return fmt.Sprintf("IF OBJECT_ID(N'dbo.%s', N'U') IS NULL CREATE TABLE dbo.%s %s", table, table, match[2])
		}
		if match := createIndex.FindStringSubmatch(statement); match != nil {
			unique := strings.TrimSpace(match[1])
			if unique != "" {
				unique += " "
			}
			index, table := databaseObjectName(match[2], driver), databaseObjectName(match[3], driver)
			return fmt.Sprintf("IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'%s' AND object_id = OBJECT_ID(N'dbo.%s')) CREATE %sINDEX %s ON %s%s", index, table, unique, index, table, match[4])
		}
	}
	return statement
}

func adaptSQLDialect(query, driver string) string {
	driver = normalizeDriver(driver)
	if driver != "pgx" && driver != "mysql" && driver != "sqlserver" {
		return query
	}
	if driver == "sqlserver" || driver == "mysql" || driver == "pgx" {
		query = adaptRemoteRowIDBatchDelete(query, driver)
	}
	if match := insertIgnore.FindStringSubmatch(query); match != nil {
		table, columns, values := match[1], match[2], match[3]
		switch driver {
		case "pgx":
			query = `INSERT INTO ` + table + ` (` + columns + `) VALUES (` + values + `) ON CONFLICT DO NOTHING`
		case "mysql":
			query = `INSERT IGNORE INTO ` + table + ` (` + columns + `) VALUES (` + values + `)`
		case "sqlserver":
			columnList, valueList := splitSQLList(columns), splitSQLList(values)
			key := map[string]string{"owners": "id", "security_thanks": "tracking_id", "database_cache_state": "key"}[strings.ToLower(table)]
			if key != "" && len(columnList) == len(valueList) {
				selects := make([]string, len(columnList))
				for i, column := range columnList {
					selects[i] = strings.TrimSpace(valueList[i]) + ` AS ` + strings.TrimSpace(column)
				}
				query = `MERGE ` + table + ` AS target USING (SELECT ` + strings.Join(selects, ",") + `) AS source ON target.` + key + ` = source.` + key + ` WHEN NOT MATCHED THEN INSERT (` + columns + `) VALUES (`
				for i, column := range columnList {
					columnList[i] = `source.` + strings.TrimSpace(column)
				}
				query += strings.Join(columnList, ",") + `);`
			}
		}
	}
	if match := insertUpsert.FindStringSubmatch(query); match != nil && driver == "sqlserver" {
		query = sqlServerUpsert(match[1], match[2], match[3], match[4], match[5])
	}
	if match := insertDoNothing.FindStringSubmatch(query); match != nil {
		switch driver {
		case "mysql":
			query = `INSERT IGNORE INTO ` + match[1] + ` (` + match[2] + `) VALUES (` + match[3] + `)`
		case "sqlserver":
			query = sqlServerUpsert(match[1], match[2], match[3], match[4], "")
		}
	}
	switch driver {
	case "pgx":
		query = sqliteAutoID.ReplaceAllString(query, "BIGSERIAL PRIMARY KEY")
		query = strings.ReplaceAll(query, " BLOB", " BYTEA")
		query = strings.ReplaceAll(query, " DATETIME", " TIMESTAMP")
		query = strings.ReplaceAll(query, "strftime('%s', 'now')", "EXTRACT(EPOCH FROM NOW())::bigint")
		query = strings.ReplaceAll(query, "strftime('%s','now')", "EXTRACT(EPOCH FROM NOW())::bigint")
	case "mysql":
		query = strings.ReplaceAll(query, `ESCAPE '\'`, `ESCAPE '\\'`)
		query = mysqlTextDefault.ReplaceAllString(query, "TEXT$1 DEFAULT (CONCAT($2))")
		query = mysqlBoundedTextColumn.ReplaceAllString(query, "$1 VARCHAR(191)")
		query = sqliteAutoID.ReplaceAllString(query, "BIGINT AUTO_INCREMENT PRIMARY KEY")
		query = strings.ReplaceAll(query, " BLOB", " LONGBLOB")
		query = regexp.MustCompile(`(?i)\b(is_link|revoked|cve_requested|visible|enabled|success)\s+INTEGER\b`).ReplaceAllString(query, "$1 BOOLEAN")
		query = strings.ReplaceAll(query, "strftime('%s', 'now')", "UNIX_TIMESTAMP(UTC_TIMESTAMP())")
		query = strings.ReplaceAll(query, "strftime('%s','now')", "UNIX_TIMESTAMP(UTC_TIMESTAMP())")
		if match := regexp.MustCompile(`(?is)^\s*INSERT\s+INTO\s+([a-zA-Z0-9_]+)(.*)\s+ON\s+CONFLICT\s*\([^)]*\)\s*DO\s+UPDATE\s+SET\s*(.*)$`).FindStringSubmatch(query); match != nil {
			assignments := regexp.MustCompile(`(?i)excluded\.([a-zA-Z0-9_]+)`).ReplaceAllString(match[3], "VALUES($1)")
			query = `INSERT INTO ` + match[1] + match[2] + ` ON DUPLICATE KEY UPDATE ` + assignments
		}
	default:
		if createTable.MatchString(query) {
			query = replaceTextDeclarations(query)
		}
		query = regexp.MustCompile(`(?i)\bcredit_name\s+NVARCHAR\(MAX\)`).ReplaceAllString(query, "credit_name NVARCHAR(200)")
		query = mssqlBoundedTextColumn.ReplaceAllString(query, "$1 NVARCHAR(450)")
		query = mssqlCompositeTextColumn.ReplaceAllString(query, "$1 NVARCHAR(300)")
		query = sqliteAutoID.ReplaceAllString(query, "BIGINT IDENTITY(1,1) PRIMARY KEY")
		query = strings.ReplaceAll(query, " BLOB", " VARBINARY(MAX)")
		query = replaceSQLKeyword(query, "BOOLEAN", "BIT")
		query = replaceSQLKeyword(query, "TRUE", "1")
		query = replaceSQLKeyword(query, "FALSE", "0")
		query = regexp.MustCompile(`(?i)\bDATETIME\b`).ReplaceAllString(query, "DATETIME2")
		query = regexp.MustCompile(`(?i)\b(is_link|revoked|cve_requested|visible|enabled|success)\s+INTEGER\b`).ReplaceAllString(query, "$1 BIT")
		query = strings.ReplaceAll(query, "strftime('%s', 'now')", "DATEDIFF_BIG(SECOND, '1970-01-01', SYSUTCDATETIME())")
		query = strings.ReplaceAll(query, "strftime('%s','now')", "DATEDIFF_BIG(SECOND, '1970-01-01', SYSUTCDATETIME())")
		query = regexp.MustCompile(`(?i)\bsubstr\s*\(`).ReplaceAllString(query, "SUBSTRING(")
		query = regexp.MustCompile(`(?i)\bSUBSTRING\(\s*([a-zA-Z_][a-zA-Z0-9_]*)\s*,\s*-([0-9]+)\s*\)`).ReplaceAllString(query, "RIGHT($1, $2)")
		query = regexp.MustCompile(`(?i)\blength\s*\(`).ReplaceAllString(query, "LEN(")
		query = regexp.MustCompile(`(?i)INSERT\s+OR\s+IGNORE\s+INTO`).ReplaceAllString(query, "INSERT INTO")
	}
	query = strftimeColumn.ReplaceAllStringFunc(query, func(match string) string {
		column := strftimeColumn.FindStringSubmatch(match)[1]
		switch driver {
		case "pgx":
			return "EXTRACT(EPOCH FROM " + column + "::timestamp)::bigint"
		case "mysql":
			return "UNIX_TIMESTAMP(" + column + ")"
		default:
			return "DATEDIFF_BIG(SECOND, '1970-01-01', " + column + ")"
		}
	})
	query = sqliteTypeofText.ReplaceAllStringFunc(query, func(match string) string {
		column := sqliteTypeofText.FindStringSubmatch(match)[1]
		switch driver {
		case "pgx":
			return "pg_typeof(" + column + ")::text IN ('text', 'character varying')"
		case "mysql":
			return column + ` REGEXP '^[0-9]{4}-[0-9]{2}-[0-9]{2}'`
		default:
			return "SQL_VARIANT_PROPERTY(" + column + ", 'BaseType') IN ('varchar', 'nvarchar', 'text')"
		}
	})
	if driver == "pgx" || driver == "mysql" || driver == "sqlserver" {
		query = regexp.MustCompile(`(?i)\bAS\s+INTEGER\b`).ReplaceAllString(query, "AS BIGINT")
	}
	if driver == "pgx" || driver == "mysql" || driver == "sqlserver" {
		query = regexp.MustCompile(`(?i)\bINTEGER\b`).ReplaceAllString(query, "BIGINT")
	}
	if driver == "pgx" || driver == "sqlserver" {
		query = replaceDateFunctions(query)
	}
	return query
}

func replaceSQLKeyword(query, keyword, replacement string) string {
	var out strings.Builder
	out.Grow(len(query))
	for i := 0; i < len(query); {
		if query[i] == '\'' || query[i] == '"' || query[i] == '`' || query[i] == '[' {
			start := i
			close := query[i]
			if close == '[' {
				close = ']'
			}
			i++
			for i < len(query) {
				if query[i] == close {
					i++
					if i < len(query) && query[i] == close {
						i++
						continue
					}
					break
				}
				i++
			}
			out.WriteString(query[start:i])
			continue
		}
		if i+1 < len(query) && query[i:i+2] == "--" {
			start := i
			for i < len(query) && query[i] != '\n' {
				i++
			}
			out.WriteString(query[start:i])
			continue
		}
		if i+1 < len(query) && query[i:i+2] == "/*" {
			start := i
			i += 2
			for i+1 < len(query) && query[i:i+2] != "*/" {
				i++
			}
			if i+1 < len(query) {
				i += 2
			}
			out.WriteString(query[start:i])
			continue
		}
		if isSQLIdentifierStart(query[i]) {
			start := i
			i++
			for i < len(query) && isSQLIdentifierPart(query[i]) {
				i++
			}
			word := query[start:i]
			if strings.EqualFold(word, keyword) {
				out.WriteString(replacement)
			} else {
				out.WriteString(word)
			}
			continue
		}
		out.WriteByte(query[i])
		i++
	}
	return out.String()
}

func replaceDateFunctions(query string) string {
	var out strings.Builder
	out.Grow(len(query) + 16)
	for i := 0; i < len(query); {
		if i+5 <= len(query) && strings.EqualFold(query[i:i+5], "DATE(") && (i == 0 || !isSQLIdentifierByte(query[i-1])) {
			depth, end := 1, i+5
			for end < len(query) && depth > 0 {
				switch query[end] {
				case '\'':
					end++
					for end < len(query) {
						if query[end] == '\'' {
							end++
							if end < len(query) && query[end] == '\'' {
								end++
								continue
							}
							break
						}
						end++
					}
				case '(':
					depth++
					end++
				case ')':
					depth--
					end++
				default:
					end++
				}
			}
			if depth == 0 {
				out.WriteString("CAST(")
				out.WriteString(query[i+5 : end-1])
				out.WriteString(" AS DATE)")
				i = end
				continue
			}
		}
		out.WriteByte(query[i])
		i++
	}
	return out.String()
}

func replaceTextDeclarations(query string) string {
	var out strings.Builder
	out.Grow(len(query) + 16)
	for i := 0; i < len(query); {
		if query[i] == '\'' {
			start := i
			i++
			for i < len(query) {
				if query[i] == '\'' {
					i++
					if i < len(query) && query[i] == '\'' {
						i++
						continue
					}
					break
				}
				i++
			}
			out.WriteString(query[start:i])
			continue
		}
		if i+4 <= len(query) && strings.EqualFold(query[i:i+4], "TEXT") && (i == 0 || !isSQLIdentifierByte(query[i-1])) && (i+4 == len(query) || !isSQLIdentifierByte(query[i+4])) {
			if textTypeDeclaration.MatchString(strings.TrimSpace(query[i+4:])) {
				out.WriteString("NVARCHAR(MAX)")
				i += 4
				continue
			}
		}
		out.WriteByte(query[i])
		i++
	}
	return out.String()
}

func isSQLIdentifierByte(value byte) bool {
	return value == '_' || value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value >= '0' && value <= '9'
}

func rewriteDatabaseQuery(query, driver string, args []any) (string, []any) {
	if normalizeDriver(driver) == "pgx" {
		args = normalizePostgresBooleanArgs(args)
	}
	if normalizeDriver(driver) == "sqlserver" {
		query, args = adaptMSSQLLimit(query, args)
	}
	return rewriteDatabaseIdentifiers(query, driver), args
}

func normalizePostgresBooleanArgs(args []any) []any {
	var normalized []any
	for index, argument := range args {
		value, ok := argument.(bool)
		if !ok {
			continue
		}
		if normalized == nil {
			normalized = append([]any(nil), args...)
		}
		if value {
			normalized[index] = int64(1)
		} else {
			normalized[index] = int64(0)
		}
	}
	if normalized != nil {
		return normalized
	}
	return args
}

func adaptRemoteRowIDBatchDelete(query, driver string) string {
	match := mssqlRowIDBatchDelete.FindStringSubmatch(query)
	if match == nil || !strings.EqualFold(match[1], match[2]) {
		return query
	}
	switch normalizeDriver(driver) {
	case "mysql":
		return fmt.Sprintf("DELETE FROM %s WHERE %s LIMIT %s", match[1], match[3], match[4])
	case "pgx":
		return fmt.Sprintf("DELETE FROM %s WHERE ctid IN (SELECT ctid FROM %s WHERE %s LIMIT %s)", match[1], match[1], match[3], match[4])
	default:
		return fmt.Sprintf("DELETE TOP (%s) FROM %s WHERE %s", match[4], match[1], match[3])
	}
}

func adaptMSSQLLimit(query string, args []any) (string, []any) {
	if match := mssqlLimitOffset.FindStringSubmatch(query); match != nil {
		prefix := strings.TrimSpace(query[:len(query)-len(match[0])])
		if !strings.Contains(strings.ToUpper(prefix), " ORDER BY ") {
			prefix += " ORDER BY (SELECT NULL)"
		}
		if len(args) >= 2 {
			args = append([]any(nil), args...)
			args[len(args)-2], args[len(args)-1] = args[len(args)-1], args[len(args)-2]
		}
		return prefix + " OFFSET ? ROWS FETCH NEXT ? ROWS ONLY", args
	}
	match := mssqlLimitOnly.FindStringSubmatch(query)
	if match == nil {
		return query, args
	}
	prefix := strings.TrimSpace(query[:len(query)-len(match[0])])
	if !strings.Contains(strings.ToUpper(prefix), " ORDER BY ") {
		prefix += " ORDER BY (SELECT NULL)"
	}
	return prefix + " OFFSET 0 ROWS FETCH NEXT " + match[1] + " ROWS ONLY", args
}

func splitSQLList(value string) []string {
	var parts []string
	start, depth := 0, 0
	quote := byte(0)
	for i := 0; i < len(value); i++ {
		if quote != 0 {
			if value[i] == quote {
				if i+1 < len(value) && value[i+1] == quote {
					i++
				} else {
					quote = 0
				}
			}
			continue
		}
		switch value[i] {
		case '\'', '"', '`':
			quote = value[i]
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, strings.TrimSpace(value[start:i]))
				start = i + 1
			}
		}
	}
	return append(parts, strings.TrimSpace(value[start:]))
}

func sqlServerUpsert(table, columns, values, keys, assignments string) string {
	columnList, valueList, keyList := splitSQLList(columns), splitSQLList(values), splitSQLList(keys)
	if len(columnList) != len(valueList) || len(keyList) == 0 {
		return `INSERT INTO ` + table + ` (` + columns + `) VALUES (` + values + `)`
	}
	selects := make([]string, len(columnList))
	for i, column := range columnList {
		selects[i] = valueList[i] + ` AS ` + column
	}
	match := make([]string, len(keyList))
	for i, key := range keyList {
		key = strings.TrimSpace(key)
		match[i] = `target.` + key + ` = source.` + key
	}
	assignments = regexp.MustCompile(`(?i)excluded\.([a-zA-Z0-9_]+)`).ReplaceAllString(assignments, `source.$1`)
	query := `MERGE ` + table + ` AS target USING (SELECT ` + strings.Join(selects, ",") + `) AS source ON ` + strings.Join(match, ` AND `)
	if assignments != "" {
		query += ` WHEN MATCHED THEN UPDATE SET ` + assignments
	}
	insertValues := make([]string, len(columnList))
	for i, column := range columnList {
		insertValues[i] = `source.` + strings.TrimSpace(column)
	}
	return query + ` WHEN NOT MATCHED THEN INSERT (` + columns + `) VALUES (` + strings.Join(insertValues, ",") + `);`
}
