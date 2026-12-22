import 'dart:async';
import 'dart:io';
import 'dart:math';

import 'package:flutter_test/flutter_test.dart';
import 'package:path/path.dart' as p;
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/agent/process_host.dart';
import 'package:tether_desktop_gui/state/controller_controller.dart';
import 'package:tether_desktop_gui/state/session_manager.dart';
import 'package:tether_desktop_gui/ui/session_common.dart';

class FakeHost extends ProcessHost {
  final _lines = StreamController<HostLine>.broadcast();
  final _exits = StreamController<int>.broadcast();
  List<String> args = [];

  @override
  Stream<HostLine> get lines => _lines.stream;

  @override
  Stream<int> get exits => _exits.stream;

  @override
  int get pid => 4242;

  @override
  Future<void> spawn(
    String binary,
    List<String> args,
    Map<String, String> env,
  ) async {
    this.args = args;
  }

  @override
  void kill() {}

  void emit(String line) => _lines.add(HostLine(line, false));
}

class HostFactory {
  final List<FakeHost> hosts = [];

  FakeHost call() {
    final h = FakeHost();
    hosts.add(h);
    return h;
  }

  FakeHost elevated(String dir) => call();
}

void main() {
  late Directory home;
  late HostFactory factory;
  late SessionManager manager;

  setUp(() {
    home = Directory.systemTemp.createTempSync('tether-multi-session');
    factory = HostFactory();
    manager = SessionManager(
      home: home.path,
      resolveAgentBinary: () => 'fake/tether-agent',
      resolveCliBinary: () => null,
      hostFactory: factory.call,
      elevatedHostFactory: factory.elevated,
      random: Random(17),
    );
  });

  tearDown(() async {
    manager.dispose();
    await Future<void>.delayed(const Duration(milliseconds: 60));
    try {
      if (home.existsSync()) home.deleteSync(recursive: true);
    } catch (_) {
      // 临时目录清理失败不影响断言。
    }
  });

  test(
    'two agent and two controller sessions coexist without interfering',
    () async {
      final a1 = manager.createAgent(name: 'a1', relay: 'ws://127.0.0.1:8091');
      final a2 = manager.createAgent(
        name: 'a2',
        relay: 'ws://127.0.0.1:8091',
        long: true,
      );
      final c1 = manager.createController(name: 'c1', code: 'ABCD-1234');
      final c2 = manager.createController(name: 'c2', code: 'EFGH-5678');
      await manager.start(a1.id);
      await manager.start(a2.id);

      expect(manager.sessions.length, 4);
      expect(manager.sessions.where((e) => e.isAgent).length, 2);
      expect(manager.sessions.where((e) => !e.isAgent).length, 2);
      expect(manager.liveCount, 2);

      // 每条被控端会话有自己的 home、状态镜像与提权目录。
      expect(a1.agent!.agentHome, isNot(a2.agent!.agentHome));
      expect(a1.agent!.agentHome, p.join(home.path, 'agents', a1.id));
      expect(a2.agent!.agentHome, p.join(home.path, 'agents', a2.id));
      expect(
        File(p.join(home.path, 'ui-${a1.id}-state.json')).existsSync(),
        isTrue,
      );
      expect(
        File(p.join(home.path, 'ui-${a2.id}-state.json')).existsSync(),
        isTrue,
      );

      // 控制端审计文件按 sid 派生，两条会话互不混杂。
      c1.controller!.state.sid = 'aaaaaaaa1111';
      c2.controller!.state.sid = 'bbbbbbbb2222';
      expect(p.basename(c1.controller!.auditPath), 'client-audit-aaaaaaaa.log');
      expect(p.basename(c2.controller!.auditPath), 'client-audit-bbbbbbbb.log');

      // 一条被控端会话进入冷却，另一条不受影响（Requirement 1.8）。
      factory.hosts[0].emit(
        '[pair] relay quota/auth window: '
        'wss: relay error rate_limited: quota (waiting 10m0s, not exiting)',
      );
      await Future<void>.delayed(Duration.zero);
      expect(a1.agent!.state.status, SessionStatus.retrying);
      expect(a1.agent!.state.cooldownUntil, isNotNull);
      expect(cooldownText(a1), isNotNull);
      expect(a2.agent!.state.cooldownUntil, isNull);
      expect(cooldownText(a2), isNull);
      expect(c1.controller!.state.cooldownUntil, isNull);
    },
  );

  test(
    'the tray menu lists every session with exactly one action each',
    () async {
      final a1 = manager.createAgent(name: 'box', relay: 'ws://127.0.0.1:8091');
      final a2 = manager.createAgent(
        name: 'keeper',
        relay: 'ws://127.0.0.1:8091',
        long: true,
      );
      final c1 = manager.createController(name: 'prod', code: 'ABCD-1234');
      final c2 = manager.createController(name: 'stage', code: 'EFGH-5678');
      await manager.start(a1.id);

      final entries = buildTrayEntries(manager);
      expect(entries.first.action, 'status');
      expect(entries.first.enabled, isFalse);
      expect(entries[1].action, 'show');
      expect(entries[1].separatorBefore, isTrue);
      expect(entries.last.action, 'quit');
      expect(entries.last.separatorBefore, isTrue);

      final actions = entries.map((e) => e.action).toList();
      expect(actions.where((a) => a.startsWith('info:')).length, 4);
      expect(
        actions,
        containsAllInOrder([
          'info:${a1.id}',
          'stop:${a1.id}',
          'info:${a2.id}',
          'start:${a2.id}',
          'info:${c1.id}',
          'start:${c1.id}',
          'info:${c2.id}',
          'start:${c2.id}',
        ]),
      );
      // 存活会话给「停止」，未存活的给「启动」；每条会话只有一个动作。
      expect(actions.where((a) => a.endsWith(a1.id)).length, 2);
      expect(
        entries.firstWhere((e) => e.action == 'stop:${a1.id}').label,
        contains('停止'),
      );
      expect(
        entries.firstWhere((e) => e.action == 'start:${c2.id}').label,
        contains('启动'),
      );
    },
  );

  test(
    'start prefers attaching to the existing sid without pairing again',
    () async {
      final calls = <List<String>>[];
      final environments = <Map<String, String>>[];
      final c = ControllerController(
        resolveCli: () => 'fake/tether-control',
        home: home.path,
        extraEnv: const {'TETHER_HOME': 'wrong-home'},
        runner: (cli, args, timeout, env) async {
          calls.add(args);
          environments.add(env);
          return ProcessResult(
            0,
            0,
            '[{"sid":"abcdef1234","name":"box","state":"ONLINE","mode":"gui","ttl_left_sec":-1,"long":true}]',
            '',
          );
        },
      );
      addTearDown(c.dispose);
      c.state.code = 'ABCD-1234';
      c.state.sid = 'abcdef1234';
      expect(c.effectiveLong, isNull);

      await c.start();

      expect(calls, [
        ['ls', '--json'],
      ]);
      expect(environments.single['TETHER_HOME'], home.path);
      expect(c.state.status, SessionStatus.paired);
      expect(c.state.sessionName, 'box');
      expect(c.state.mode, 'gui');
      expect(c.effectiveLong, isTrue);
    },
  );

  test('controller TTL counts down locally between remote samples', () async {
    var now = DateTime.utc(2026, 12, 8, 12);
    final c = ControllerController(
      resolveCli: () => 'fake/tether-control',
      home: home.path,
      now: () => now,
      runner: (cli, args, timeout, env) async => ProcessResult(
        0,
        0,
        '[{"sid":"abcdef1234","name":"box","state":"ONLINE","ttl_left_sec":120,"long":false}]',
        '',
      ),
    );
    addTearDown(c.dispose);
    c.state.sid = 'abcdef1234';
    expect(c.effectiveLong, isNull);
    await c.start();

    expect(c.effectiveLong, isFalse);
    expect(c.ttlLeft.inSeconds, 120);
    now = now.add(const Duration(seconds: 1));
    expect(c.ttlLeft.inSeconds, 119);
    now = now.add(const Duration(seconds: 119));
    expect(c.ttlLeft, Duration.zero);
  });

  test('controller follows STALE to retrying and ONLINE back to paired', () async {
    var remoteState = 'STALE';
    final c = ControllerController(
      resolveCli: () => 'fake/tether-control',
      home: home.path,
      runner: (cli, args, timeout, env) async => ProcessResult(
        0,
        0,
        '[{"sid":"abcdef1234","name":"box","state":"$remoteState","ttl_left_sec":-1,"long":true}]',
        '',
      ),
    );
    addTearDown(c.dispose);
    c.state.sid = 'abcdef1234';

    await c.start();
    expect(c.state.status, SessionStatus.retrying);
    expect(c.state.remoteState, 'STALE');

    remoteState = 'ONLINE';
    await c.start();
    expect(c.state.status, SessionStatus.paired);
    expect(c.state.errorText, isEmpty);
  });

  test('controller never shows OFFLINE as paired', () async {
    final c = ControllerController(
      resolveCli: () => 'fake/tether-control',
      home: home.path,
      runner: (cli, args, timeout, env) async => ProcessResult(
        0,
        0,
        '[{"sid":"abcdef1234","name":"box","state":"OFFLINE","ttl_left_sec":0,"long":false}]',
        '',
      ),
    );
    addTearDown(c.dispose);
    c.state.sid = 'abcdef1234';
    c.state.status = SessionStatus.paired;

    await c.start();
    expect(c.state.status, SessionStatus.stopped);
    expect(c.state.errorText, contains('离线'));
  });

  test('start falls back to pairing when the previous sid is gone', () async {
    final calls = <List<String>>[];
    var pool = '[]';
    final c = ControllerController(
      resolveCli: () => 'fake/tether-control',
      home: home.path,
      runner: (cli, args, timeout, env) async {
        calls.add(args);
        if (args.first == 'ls') return ProcessResult(0, 0, pool, '');
        pool = '[{"sid":"abcdef1234","name":"box","state":"ONLINE","ttl_left_sec":-1,"long":true}]';
        return ProcessResult(0, 0, 'connected: box (sid abcdef1234)\n', '');
      },
    );
    addTearDown(c.dispose);
    c.state.code = 'ABCD-1234';
    c.state.sid = 'deadbeef';

    await c.start();

    expect(calls.map((a) => a.first), ['ls', 'connect', 'ls']);
    final connectArgs = calls.where((a) => a.first == 'connect').single;
    expect(connectArgs, contains('ABCD-1234'));
    expect(connectArgs, isNot(contains('--mode')));
    expect(connectArgs, isNot(contains('--long')));
    expect(c.state.status, SessionStatus.paired);
    expect(c.state.sid, 'abcdef1234');
  });

  test(
    'a rate-limited connect backs off and retries only this session',
    () async {
      final calls = <List<String>>[];
      var connects = 0;
      final c = ControllerController(
        resolveCli: () => 'fake/tether-control',
        home: home.path,
        runner: (cli, args, timeout, env) async {
          calls.add(args);
          if (args.first == 'ls') return ProcessResult(0, 0, '[]', '');
          connects++;
          if (connects == 1) {
            return ProcessResult(
              0,
              1,
              '',
              'wss: relay error rate_limited: too many attempts from this IP',
            );
          }
          return ProcessResult(0, 0, 'connected: box (sid abcdef1234)\n', '');
        },
        cooldownBackoff: (_) => const Duration(milliseconds: 20),
      );
      addTearDown(c.dispose);
      final other = ControllerController(
        resolveCli: () => 'fake/tether-control',
        home: home.path,
        runner: (cli, args, timeout, env) async =>
            ProcessResult(0, 0, '[]', ''),
      );
      addTearDown(other.dispose);

      c.state.code = 'ABCD-1234';
      await c.start();

      // 第一次被限流：进入冷却而不是立刻失败，也不影响另一条会话。
      expect(c.state.status, SessionStatus.retrying);
      expect(c.state.cooldownUntil, isNotNull);
      expect(c.state.errorText, contains('冷却'));
      expect(other.state.cooldownUntil, isNull);
      expect(other.state.status, SessionStatus.config);

      await Future<void>.delayed(const Duration(milliseconds: 120));
      expect(calls.where((a) => a.first == 'connect').length, 2);
      expect(c.state.sid, 'abcdef1234');
      expect(c.state.cooldownUntil, isNull);
      expect(other.state.cooldownUntil, isNull);
    },
  );

  test('cooldown retries stop after the bounded attempt budget', () async {
    var connects = 0;
    final c = ControllerController(
      resolveCli: () => 'fake/tether-control',
      home: home.path,
      runner: (cli, args, timeout, env) async {
        if (args.first == 'ls') return ProcessResult(0, 0, '[]', '');
        connects++;
        return ProcessResult(0, 1, '', 'wss: relay error rate_limited: quota');
      },
      cooldownBackoff: (_) => const Duration(milliseconds: 10),
      maxCooldownRetries: 2,
    );
    addTearDown(c.dispose);

    c.state.code = 'ABCD-1234';
    await c.start();
    expect(c.state.status, SessionStatus.retrying);
    await Future<void>.delayed(const Duration(milliseconds: 120));

    // 1 次首连 + 2 次自动重试 = 3 次 connect，之后落到「异常」，不再无限重试。
    expect(connects, 3);
    expect(c.state.status, SessionStatus.error);
    expect(c.state.errorText, contains('rate_limited'));
    expect(c.state.cooldownUntil, isNull);
  });
}
