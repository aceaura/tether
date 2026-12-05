import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:path/path.dart' as p;

import '../services/elevated_scripts.dart';
import 'log_tail.dart';
import 'process_host.dart';

/// Runs the agent behind the OS elevation prompt.
///
/// The elevated child has no pipe back to this process — Windows elevation
/// goes through ShellExecute and macOS through `do shell script`, neither of
/// which passes handles — so its wrapper redirects merged output into a file
/// that [LogTail] reads, and records pid + exit code. Stopping it needs a
/// second elevation prompt: a non-elevated process cannot signal an elevated
/// one.
class ElevatedHost implements AgentHost {
  ElevatedHost(this.dir);

  final String dir;
  final _lines = StreamController<HostLine>.broadcast();
  final _exits = StreamController<int>.broadcast();
  LogTail? _tail;
  Timer? _poll;
  Process? _launcher;
  String _log = '';
  String _pidFile = '';
  String _exitFile = '';
  int _pid = 0;
  bool _running = false;
  bool _exited = true;
  bool _sawPid = false;
  bool _launcherDone = false;
  bool _killRequested = false;
  DateTime? _spawnedAt;

  @override
  Stream<HostLine> get lines => _lines.stream;
  @override
  Stream<int> get exits => _exits.stream;
  @override
  int get pid => _pid;
  @override
  bool get running => _running;

  @override
  Future<void> spawn(String binary, List<String> args, Map<String, String> env) async {
    // The wrapper starts a fresh process tree, so proxies the piped host would
    // have inherited from this one have to be handed over explicitly.
    final full = {
      for (final k in const [
        'HTTPS_PROXY',
        'HTTP_PROXY',
        'NO_PROXY',
        'https_proxy',
        'http_proxy',
        'no_proxy',
      ])
        if ((Platform.environment[k] ?? '').isNotEmpty) k: Platform.environment[k]!,
      ...env,
    };
    final bad = firstUnsafeValue([binary, dir, ...args, ...full.values]);
    if (bad != null) {
      _emit('提权会话拒绝启动：参数含引号或换行（$bad）', stderr: true);
      _finish(-1);
      return;
    }

    Directory(dir).createSync(recursive: true);
    _log = p.join(dir, 'agent.log');
    _pidFile = p.join(dir, 'pid.txt');
    _exitFile = p.join(dir, 'exit.txt');
    for (final f in [_log, _pidFile, _exitFile]) {
      final x = File(f);
      if (x.existsSync()) x.deleteSync();
    }
    File(_log).createSync();
    File(p.join(dir, 'run.cmd')).writeAsStringSync(
        buildRunCmd(binary: binary, args: args, env: full, logPath: _log),
        flush: true);
    File(p.join(dir, 'launch.ps1'))
        .writeAsStringSync(buildLaunchPs1(dir: dir), flush: true);
    File(p.join(dir, 'run.sh')).writeAsStringSync(
        buildRunSh(binary: binary, args: args, env: full, logPath: _log, dir: dir),
        flush: true);

    _pid = 0;
    _sawPid = false;
    _launcherDone = false;
    _killRequested = false;
    _running = true;
    _exited = false;
    _spawnedAt = DateTime.now();
    _tail = LogTail(_log)..start();
    _tail!.lines.listen((l) => _emit(l));
    _poll = Timer.periodic(const Duration(milliseconds: 300), (_) => _pump());

    final cmd = _launchCommand();
    try {
      final proc = await Process.start(cmd.exe, cmd.args);
      _launcher = proc;
      final err = StringBuffer();
      proc.stdout.drain<void>();
      proc.stderr.transform(utf8.decoder).listen(err.write);
      proc.exitCode.then((code) => _onLauncherExit(code, err.toString()));
    } catch (e) {
      _emit('提权启动失败：$e${Platform.isLinux ? '；没有 pkexec 时请在终端手动执行：sudo sh ${p.join(dir, 'run.sh')}' : ''}',
          stderr: true);
      _finish(-1);
    }
  }

  ({String exe, List<String> args}) _launchCommand() {
    if (Platform.isWindows) {
      final ps1 = psQuote(p.join(dir, 'launch.ps1'));
      return (
        exe: 'powershell',
        args: [
          '-NoProfile',
          '-NonInteractive',
          '-Command',
          "Start-Process -Verb RunAs -FilePath 'powershell.exe' "
              "-ArgumentList '-NoProfile','-ExecutionPolicy','Bypass','-File',$ps1",
        ],
      );
    }
    final sh = p.join(dir, 'run.sh');
    if (Platform.isMacOS) {
      final lit = sh.replaceAll(r'\', r'\\');
      return (
        exe: 'osascript',
        args: ['-e', 'do shell script ("sh " & quoted form of "$lit") with administrator privileges'],
      );
    }
    return (exe: 'pkexec', args: ['sh', sh]);
  }

  ({String exe, List<String> args}) _killCommand(int pid) {
    if (Platform.isWindows) {
      return (
        exe: 'powershell',
        args: [
          '-NoProfile',
          '-NonInteractive',
          '-Command',
          "Start-Process -Verb RunAs -FilePath 'taskkill.exe' "
              "-ArgumentList '/PID','$pid','/T','/F' -WindowStyle Hidden",
        ],
      );
    }
    if (Platform.isMacOS) {
      return (
        exe: 'osascript',
        args: ['-e', 'do shell script "kill $pid" with administrator privileges'],
      );
    }
    return (exe: 'pkexec', args: ['kill', '$pid']);
  }

  void _onLauncherExit(int code, String errText) {
    _launcher = null;
    _launcherDone = true;
    if (_exited || _sawPid) return;
    // Windows: the outer shell exits as soon as UAC is accepted, before the
    // elevated wrapper has written its pid file.
    if (code == 0) return;
    final first = errText.trim().split('\n').first.trim();
    _emit('提权启动被取消或失败（退出码 $code）${first.isEmpty ? '' : '：$first'}', stderr: true);
    _finish(-1);
  }

  void _pump() {
    if (_exited) return;
    _tail?.pump();
    if (!_sawPid) {
      final f = File(_pidFile);
      if (f.existsSync()) {
        final v = int.tryParse(f.readAsStringSync().trim());
        if (v != null) {
          _pid = v;
          _sawPid = true;
        }
      } else if (_launcherDone &&
          _spawnedAt != null &&
          DateTime.now().difference(_spawnedAt!).inSeconds > 20) {
        _emit('等待提权授权超时：没有检测到授权确认', stderr: true);
        _finish(-1);
        return;
      }
    }
    final ef = File(_exitFile);
    if (!ef.existsSync()) return;
    final code = int.tryParse(ef.readAsStringSync().trim());
    if (code == null) return; // Set-Content may still be mid-write
    _tail?.pump();
    _finish(code);
  }

  /// The elevated agent has no stdin pipe, so it runs with policy auto and
  /// never asks for a y/n key.
  @override
  void writeKey(String key) {}

  @override
  void kill() {
    if (_exited || _killRequested) return;
    final pid = _pid;
    if (pid == 0) {
      _emit('提权会话还没拿到进程号，请在授权窗口里直接结束它', stderr: true);
      return;
    }
    _killRequested = true;
    final cmd = _killCommand(pid);
    Process.start(cmd.exe, cmd.args).then((proc) {
      proc.stdout.drain<void>();
      proc.stderr.drain<void>();
    }, onError: (Object e) {
      _killRequested = false;
      _emit('停止提权会话失败：$e', stderr: true);
    });
  }

  @override
  Future<void> dispose() async {
    kill();
    _poll?.cancel();
    _poll = null;
    await _tail?.dispose();
    _launcher?.kill();
    await _lines.close();
    await _exits.close();
  }

  void _emit(String line, {bool stderr = false}) {
    if (!_lines.isClosed) _lines.add(HostLine(line, stderr));
  }

  void _finish(int code) {
    if (_exited) return;
    _exited = true;
    _running = false;
    _poll?.cancel();
    _poll = null;
    if (!_exits.isClosed) _exits.add(code);
  }
}
