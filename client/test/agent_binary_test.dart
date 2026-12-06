import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:path/path.dart' as p;
import 'package:tether_desktop_gui/services/agent_binary.dart';

/// 覆盖 `agent_binary.dart` 的解析顺序：define > 包内 assets > 可执行文件同目录
/// `bin/`（macOS 追加 `Contents/Resources/bin`）—— Requirement 7.4 / 8.4。
void main() {
  late Directory root;

  setUp(() => root = Directory.systemTemp.createTempSync('tether-bin-'));
  tearDown(() => root.deleteSync(recursive: true));

  String name(String stem, [String? os]) =>
      (os ?? currentOs()) == 'windows' ? '$stem.exe' : stem;

  /// 造一个假二进制；非 Windows 平台按需补可执行位。
  String write(String rel, {bool exec = true}) {
    final f = File(p.join(root.path, rel));
    f.parent.createSync(recursive: true);
    f.writeAsStringSync('fake');
    if (exec && !Platform.isWindows) {
      Process.runSync('chmod', ['+x', f.path]);
    }
    return f.path;
  }

  String executable([String rel = 'Tether Desktop.exe']) => p.join(root.path, rel);

  test('public resolvers stay assignable to String? Function()', () {
    // state/** 把它们当零参回调注入（agent_controller / session_manager）。
    final String? Function() agent = resolveAgentBinary;
    final String? Function() cli = resolveCliBinary;
    final String? Function() daemon = resolveDaemonBinary;
    expect(<String? Function()>[agent, cli, daemon].length, 3);
  });

  test('falls back to bin/ next to the executable (installer layout)', () {
    final expected = write(p.join('bin', name('tether-control')));
    expect(
      resolveBinaryPath('tether-control', executable: executable()),
      p.normalize(expected),
    );
  });

  test('bundled assets keep priority over the installer bin/ directory', () {
    final os = currentOs();
    final asset =
        write(p.join('data', 'flutter_assets', 'assets', 'bin', os, name('tether-control', os)));
    write(p.join('bin', name('tether-control')));
    expect(
      resolveBinaryPath('tether-control', executable: executable()),
      p.normalize(asset),
    );
  });

  test('dart-define wins over every layout, and a bogus define resolves to null', () {
    final os = currentOs();
    write(p.join('data', 'flutter_assets', 'assets', 'bin', os, name('tether-control', os)));
    write(p.join('bin', name('tether-control')));
    final defined = write('defined-tether-control');
    expect(
      resolveBinaryPath('tether-control', executable: executable(), define: defined),
      defined,
    );
    expect(
      resolveBinaryPath('tether-control',
          executable: executable(), define: p.join(root.path, 'nope')),
      isNull,
    );
  });

  test('daemon resolves from the same directory as the CLI', () {
    write(p.join('bin', name('tether-control')));
    final daemon = write(p.join('bin', name('tether-control-daemon')));
    expect(
      resolveBinaryPath('tether-control-daemon', executable: executable()),
      p.normalize(daemon),
    );
    expect(
      p.dirname(resolveBinaryPath('tether-control', executable: executable())!),
      p.dirname(resolveBinaryPath('tether-control-daemon', executable: executable())!),
    );
  });

  test('macOS candidates include ../Resources/bin relative to Contents/MacOS', () {
    final exe = p.join(root.path, 'Tether Desktop.app', 'Contents', 'MacOS', 'Tether Desktop');
    final mac = binaryCandidates('tether-control', executable: exe, os: 'macos');
    expect(mac, hasLength(3));
    expect(
      p.normalize(mac[2]),
      p.join(root.path, 'Tether Desktop.app', 'Contents', 'Resources', 'bin', 'tether-control'),
    );
    expect(
      p.normalize(mac[1]),
      p.join(root.path, 'Tether Desktop.app', 'Contents', 'MacOS', 'bin', 'tether-control'),
    );
    // 非 macOS 不探测 Resources/bin。
    expect(binaryCandidates('tether-control', executable: exe, os: 'windows'), hasLength(2));
    expect(binaryCandidates('tether-control', executable: exe, os: 'linux'), hasLength(2));
  });

  test('macOS bundle resolves from Contents/Resources/bin', () {
    final exe = p.join(root.path, 'Tether Desktop.app', 'Contents', 'MacOS', 'Tether Desktop');
    final expected =
        write(p.join('Tether Desktop.app', 'Contents', 'Resources', 'bin', 'tether-control'));
    expect(
      resolveBinaryPath('tether-control', executable: exe, os: 'macos'),
      p.normalize(expected),
    );
  }, skip: Platform.isWindows ? 'Windows 无法给文件补 POSIX 可执行位' : null);

  test('non-Windows rejects a binary without the execute bit', () {
    final f = File(p.join(root.path, 'bin', 'tether-control'));
    f.parent.createSync(recursive: true);
    f.writeAsStringSync('fake'); // 故意不 chmod +x
    expect(
      resolveBinaryPath('tether-control', executable: executable('tether-desktop'), os: 'linux'),
      isNull,
    );
  }, skip: Platform.isWindows ? 'Windows stat 从不上报可执行位' : null);

  test('nothing installed resolves to null', () {
    expect(resolveBinaryPath('tether-agent', executable: executable()), isNull);
  });
}
