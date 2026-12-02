/**
 * Split a SQL migration file into single statements (D1 batch() takes one statement per entry).
 * Understands -- and block comments, '...' and "..." strings (doubled quote = escaped quote), and
 * CREATE TRIGGER ... BEGIN ... END; bodies (the inner semicolons do not end the statement).
 * Comments are dropped; empty statements are skipped. No trailing semicolon is kept.
 */
export function splitSql(sql: string): string[] {
  const out: string[] = [];
  let cur = "";
  let trigger = false; // current statement is a CREATE TRIGGER
  let depth = 0; // BEGIN/CASE ... END nesting inside a trigger
  let word = "";

  const flushWord = () => {
    if (!word) return;
    const w = word.toUpperCase();
    if (trigger) {
      if (w === "BEGIN" || w === "CASE") depth++;
      else if (w === "END" && depth > 0) depth--;
    }
    word = "";
  };
  const end = () => {
    const s = cur.trim();
    if (s) out.push(s);
    cur = "";
    trigger = false;
    depth = 0;
  };

  for (let i = 0; i < sql.length; i++) {
    const ch = sql[i]!;
    const nx = sql[i + 1];
    if (ch === "-" && nx === "-") {
      flushWord();
      while (i < sql.length && sql[i] !== "\n") i++;
      cur += "\n";
      continue;
    }
    if (ch === "/" && nx === "*") {
      flushWord();
      const e = sql.indexOf("*/", i + 2);
      i = e < 0 ? sql.length : e + 1;
      cur += " ";
      continue;
    }
    if (ch === "'" || ch === '"') {
      flushWord();
      let j = i + 1;
      for (; j < sql.length; j++) {
        if (sql[j] === ch) {
          if (sql[j + 1] === ch) j++;
          else break;
        }
      }
      cur += sql.slice(i, j + 1);
      i = j;
      continue;
    }
    if (/[A-Za-z_]/.test(ch) || (word && /[0-9]/.test(ch))) {
      word += ch;
      cur += ch;
      continue;
    }
    flushWord();
    if (!trigger && /^create\s+(temp\s+|temporary\s+)?trigger\b/i.test(cur.trimStart())) trigger = true;
    if (ch === ";" && depth === 0) {
      end();
      continue;
    }
    cur += ch;
  }
  flushWord();
  end();
  return out;
}
