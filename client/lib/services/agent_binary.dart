import 'dart:io';

import 'package:path/path.dart' as p;

const _agentBinDefine = String.fromEnvironment('TETHER_AGENT_BIN');
const _cliBinDefine = String.fromEnvironment('TETHER_CLI_BIN');

/// define > bundled asset next to the executable (design.md R8.3).
String? resolveAgentBinary() => _resolve(_agentBinDefine, 'tether-agent');

/// The controller role drives the `tether-control` CLI; `tether-control-daemon`
/// must sit next to it
/// (internal/daemon/launch.go looks in the CLI's own directory first).
String? resolveCliBinary() => _resolve(_cliBinDefine, 'tether-control');

String? _resolve(String define, String stem) {
  if (define.isNotEmpty) {
    return File(define).existsSync() ? define : null;
  }
  final os = Platform.isWindows
      ? 'windows'
      : Platform.isMacOS
          ? 'macos'
          : 'linux';
  final name = Platform.isWindows ? '$stem.exe' : stem;
  final path = p.join(p.dirname(Platform.resolvedExecutable), 'data', 'flutter_assets', 'assets', 'bin', os, name);
  if (!File(path).existsSync()) return null;
  if (!Platform.isWindows) {
    final mode = File(path).statSync().mode;
    if ((mode & 0x49) == 0) return null; // no execute bit: pack script must chmod +x
  }
  return path;
}

String agentBuildHint() => 'go build -o client/assets/bin/<platform>/tether-agent[.exe] ./cmd/tether-agent';

String cliBuildHint() =>
    'go build -o client/assets/bin/<platform>/tether-control[.exe] ./cmd/tether-control && '
    'go build -o client/assets/bin/<platform>/tether-control-daemon[.exe] ./cmd/tether-control-daemon';
