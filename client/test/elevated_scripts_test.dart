import 'package:flutter_test/flutter_test.dart';
import 'package:tether_desktop_gui/services/elevated_scripts.dart';

void main() {
  test('run.cmd merges output into one file and escapes batch percent signs', () {
    final s = buildRunCmd(
      binary: r'C:\Program Files\tether-agent.exe',
      args: ['-relay', 'wss://relay', '-name', 'box%admin'],
      env: {'TETHER_HOME': r'C:\home'},
      logPath: r'C:\home\elevated\agent.log',
    );
    expect(s, startsWith('@echo off'));
    expect(s, contains(r'set "TETHER_HOME=C:\home"'));
    expect(s, contains(r'"C:\Program Files\tether-agent.exe"'));
    expect(s, contains('"box%%admin"'));
    expect(s, contains(r'> "C:\home\elevated\agent.log" 2>&1'));
  });

  test('launch.ps1 records pid and exit code for the non-elevated UI', () {
    final s = buildLaunchPs1(dir: r'C:\home\elevated');
    expect(s, contains(r"Start-Process -FilePath 'C:\home\elevated\run.cmd' -PassThru"));
    expect(s, contains(r"Set-Content -LiteralPath 'C:\home\elevated\pid.txt'"));
    expect(s, contains(r"Set-Content -LiteralPath 'C:\home\elevated\exit.txt'"));
    expect(s, contains(r'$p.WaitForExit()'));
  });

  test('run.sh backgrounds the agent and records pid + exit code', () {
    final s = buildRunSh(
      binary: '/opt/tether-agent',
      args: ['-relay', 'wss://relay', '-policy', 'auto'],
      env: {'TETHER_HOME': '/home/u/.tether', 'HTTPS_PROXY': 'http://127.0.0.1:7897'},
      logPath: '/tmp/elevated/agent.log',
      dir: '/tmp/elevated',
    );
    expect(s, startsWith('#!/bin/sh'));
    expect(s, contains('export HTTPS_PROXY'));
    expect(s, contains('nohup "/opt/tether-agent" "-relay" "wss://relay" "-policy" "auto"'));
    expect(s, contains('> "/tmp/elevated/agent.log" 2>&1 &'));
    expect(s, contains('pid=\$!'));
    expect(s, contains('wait "\$pid"'));
    // The separator comes from p.join, so only the file name is asserted.
    expect(s, contains(r'echo "$?" > "'));
    expect(s, contains('exit.txt"'));
  });

  test('sh quoting escapes the characters /bin/sh still honours in quotes', () {
    expect(shQuote(r'a\b"c$d`e'), r'"a\\b\"c\$d\`e"');
  });

  test('powershell quoting doubles single quotes', () {
    expect(psQuote(r"C:\it's\dir"), r"'C:\it''s\dir'");
  });

  test('firstUnsafeValue rejects quotes and newlines only', () {
    expect(firstUnsafeValue([r'C:\Program Files\x.exe', 'wss://relay', '5m']), isNull);
    expect(firstUnsafeValue(['ok', 'bad"value']), 'bad"value');
    expect(firstUnsafeValue(['bad\nvalue']), 'bad\nvalue');
  });
}
