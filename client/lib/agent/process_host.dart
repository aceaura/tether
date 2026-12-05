import 'dart:async';
import 'dart:convert';
import 'dart:io';

/// What [AgentController] needs from whatever runs the agent: a piped child
/// process, or an elevated child whose output arrives through a file.
abstract class AgentHost {
  Stream<HostLine> get lines;
  Stream<int> get exits;
  int get pid;
  bool get running;
  Future<void> spawn(String binary, List<String> args, Map<String, String> env);
  void writeKey(String key);
  void kill();
  Future<void> dispose();
}

/// Spawns the tether-agent binary and exposes its merged output as lines.
class ProcessHost implements AgentHost {
  Process? _proc;
  final _lines = StreamController<HostLine>.broadcast();
  final _exits = StreamController<int>.broadcast();
  StreamSubscription<String>? _outSub;
  StreamSubscription<String>? _errSub;

  @override
  Stream<HostLine> get lines => _lines.stream;
  @override
  Stream<int> get exits => _exits.stream;
  @override
  int get pid => _proc?.pid ?? 0;
  @override
  bool get running => _proc != null;

  @override
  Future<void> spawn(String binary, List<String> args, Map<String, String> env) async {
    final p = await Process.start(binary, args, environment: env, includeParentEnvironment: true);
    _proc = p;
    _outSub = const LineSplitter().bind(utf8.decoder.bind(p.stdout)).listen((l) {
      if (!_lines.isClosed) _lines.add(HostLine(l, false));
    });
    _errSub = const LineSplitter().bind(utf8.decoder.bind(p.stderr)).listen((l) {
      if (!_lines.isClosed) _lines.add(HostLine(l, true));
    });
    p.exitCode.then((code) {
      _proc = null;
      if (!_exits.isClosed) _exits.add(code);
    });
  }

  @override
  void writeKey(String key) {
    final p = _proc;
    if (p == null) return;
    p.stdin.write('$key\n');
  }

  @override
  void kill() {
    _proc?.kill(ProcessSignal.sigterm);
  }

  @override
  Future<void> dispose() async {
    await _outSub?.cancel();
    await _errSub?.cancel();
    kill();
    await _lines.close();
    await _exits.close();
  }
}

class HostLine {
  HostLine(this.text, this.isStderr);
  final String text;
  final bool isStderr;
}
