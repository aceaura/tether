/// Wrapper scripts for the elevated session.
///
/// An elevated child cannot inherit this process' pipes — Windows elevation
/// goes through ShellExecute (which refuses handle redirection) and macOS goes
/// through `do shell script` — so the agent is started by a tiny wrapper that
/// redirects its merged output into a file and records pid + exit code for the
/// UI. Values are pasted into a cmd batch line or a /bin/sh script, hence the
/// quoting helpers and the guard in [firstUnsafeValue].
library;

import 'package:path/path.dart' as p;

/// Returns the first value that cannot be embedded verbatim (a quote or a
/// newline would end the literal early), or null when everything is safe.
String? firstUnsafeValue(Iterable<String> values) {
  for (final v in values) {
    if (v.contains('"') || v.contains('\n') || v.contains('\r')) return v;
  }
  return null;
}

/// cmd expands `%VAR%` even inside quotes; `%%` is the batch-file escape.
String cmdQuote(String v) => '"${v.replaceAll('%', '%%')}"';

/// /bin/sh still honours `\`, `"`, `$` and backtick inside double quotes.
String shQuote(String v) {
  final escaped = v
      .replaceAll(r'\', r'\\')
      .replaceAll('"', r'\"')
      .replaceAll(r'$', r'\$')
      .replaceAll('`', r'\`');
  return '"$escaped"';
}

/// PowerShell single-quoted string: the only escape is a doubled quote.
String psQuote(String v) => "'${v.replaceAll("'", "''")}'";

/// Windows batch line: env, then the agent with stdout+stderr merged into one
/// file so the UI can tail a single ordered stream.
String buildRunCmd({
  required String binary,
  required List<String> args,
  required Map<String, String> env,
  required String logPath,
}) {
  final b = StringBuffer('@echo off\r\n');
  for (final e in env.entries) {
    b.writeln('set "${e.key}=${e.value.replaceAll('%', '%%')}"');
  }
  b.write(cmdQuote(binary));
  for (final a in args) {
    b.write(' ${cmdQuote(a)}');
  }
  b.writeln(' > ${cmdQuote(logPath)} 2>&1');
  return b.toString();
}

/// Windows launcher: runs [buildRunCmd]'s script inside the elevated context
/// and records pid + exit code, which the non-elevated UI cannot query.
String buildLaunchPs1({required String dir}) {
  final cmd = psQuote(p.join(dir, 'run.cmd'));
  final pid = psQuote(p.join(dir, 'pid.txt'));
  final exit = psQuote(p.join(dir, 'exit.txt'));
  return '''
\$ErrorActionPreference = 'Stop'
\$p = Start-Process -FilePath $cmd -PassThru -WindowStyle Hidden
Set-Content -LiteralPath $pid -Value \$p.Id
\$p.WaitForExit()
Set-Content -LiteralPath $exit -Value \$p.ExitCode
''';
}

/// Unix launcher: agent in the background, pid + exit code recorded the same
/// way. `nohup` keeps it alive when the elevation helper detaches.
String buildRunSh({
  required String binary,
  required List<String> args,
  required Map<String, String> env,
  required String logPath,
  required String dir,
}) {
  final b = StringBuffer('#!/bin/sh\n');
  for (final e in env.entries) {
    b.writeln('${e.key}=${shQuote(e.value)}');
    b.writeln('export ${e.key}');
  }
  b.write('nohup ${shQuote(binary)}');
  for (final a in args) {
    b.write(' ${shQuote(a)}');
  }
  b.writeln(' > ${shQuote(logPath)} 2>&1 &');
  b.writeln('pid=\$!');
  b.writeln('echo "\$pid" > ${shQuote(p.join(dir, 'pid.txt'))}');
  b.writeln('wait "\$pid"');
  b.writeln('echo "\$?" > ${shQuote(p.join(dir, 'exit.txt'))}');
  return b.toString();
}
