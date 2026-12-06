import 'dart:io';

import 'package:path/path.dart' as p;

const _agentBinDefine = String.fromEnvironment('TETHER_AGENT_BIN');
const _cliBinDefine = String.fromEnvironment('TETHER_CLI_BIN');

/// `--dart-define=TETHER_AGENT_BIN` > 包内 assets > 可执行文件同目录 `bin/`
/// （macOS 追加 `Contents/Resources/bin`）—— design.md §client / Requirement 7.4。
String? resolveAgentBinary() => resolveBinaryPath('tether-agent', define: _agentBinDefine);

/// The controller role drives the `tether-control` CLI; `tether-control-daemon`
/// must sit next to it
/// (internal/daemon/launch.go looks in the CLI's own directory first).
String? resolveCliBinary() => resolveBinaryPath('tether-control', define: _cliBinDefine);

/// 安装包布局里 daemon 与 CLI 落在同一个目录（Requirement 7.4 / 8.5），因此
/// 复用同一组候选目录；没有独立的 define。
String? resolveDaemonBinary() => resolveBinaryPath('tether-control-daemon');

/// Resolves [stem] (`tether-agent` / `tether-control` / `tether-control-daemon`)
/// to an absolute path, or null when none of the candidates is usable.
///
/// 顺序（Requirement 7.4）：
///   1. [define]（`TETHER_AGENT_BIN` / `TETHER_CLI_BIN`）；
///   2. 包内 assets：`<exe>/data/flutter_assets/assets/bin/<os>/<name>`；
///   3. 安装包布局：`<exe>/bin/<name>`；
///   4. macOS app bundle：`<exe>/../Resources/bin/<name>`
///      （`Platform.resolvedExecutable` 在 `Contents/MacOS/`，二进制在
///      `Contents/Resources/bin/`）。
///
/// 非 Windows 平台仍要求可执行位（打包脚本必须 `chmod +x`）。
///
/// [executable] / [os] 只用于测试注入（`windows` / `macos` / `linux`）。
String? resolveBinaryPath(
  String stem, {
  String define = '',
  String? executable,
  String? os,
}) {
  if (define.isNotEmpty) {
    return File(define).existsSync() ? define : null;
  }
  for (final candidate in binaryCandidates(stem, executable: executable, os: os)) {
    final path = p.normalize(candidate);
    if (!File(path).existsSync()) continue;
    if (!_hasExecBit(path, os)) continue;
    return path;
  }
  return null;
}

/// Candidate paths for [stem] in resolution order (see [resolveBinaryPath]).
List<String> binaryCandidates(String stem, {String? executable, String? os}) {
  final platform = os ?? currentOs();
  final dir = p.dirname(executable ?? Platform.resolvedExecutable);
  final name = platform == 'windows' ? '$stem.exe' : stem;
  return <String>[
    p.join(dir, 'data', 'flutter_assets', 'assets', 'bin', platform, name),
    p.join(dir, 'bin', name),
    if (platform == 'macos') p.join(dir, '..', 'Resources', 'bin', name),
  ];
}

/// `windows` / `macos` / `linux` —— 与 `client/assets/bin/<os>/` 目录名一致。
String currentOs() =>
    Platform.isWindows ? 'windows' : (Platform.isMacOS ? 'macos' : 'linux');

bool _hasExecBit(String path, String? os) {
  if ((os ?? currentOs()) == 'windows') return true;
  final mode = File(path).statSync().mode;
  return (mode & 0x49) != 0; // no execute bit: pack script must chmod +x
}

String agentBuildHint() => 'go build -o client/assets/bin/<platform>/tether-agent[.exe] ./cmd/tether-agent';

String cliBuildHint() =>
    'go build -o client/assets/bin/<platform>/tether-control[.exe] ./cmd/tether-control && '
    'go build -o client/assets/bin/<platform>/tether-control-daemon[.exe] ./cmd/tether-control-daemon';
