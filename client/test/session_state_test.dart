import 'dart:async';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/agent/process_host.dart';
import 'package:tether_desktop_gui/state/agent_controller.dart';
import 'package:tether_desktop_gui/state/state_mirror.dart';

class FakeHost extends ProcessHost {
  final _lines = StreamController<HostLine>.broadcast();
  final _exits = StreamController<int>.broadcast();
  List<String> args = [];
  bool killed = false;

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
  void kill() => killed = true;

  void emit(String line, {bool stderr = false}) =>
      _lines.add(HostLine(line, stderr));

  void exitWith(int code) => _exits.add(code);
}

void main() {
  late FakeHost host;
  late FakeHost elevatedHost;
  late AgentController c;
  late Directory home;

  setUp(() {
    home = Directory.systemTemp.createTempSync('tether-state-test');
    host = FakeHost();
    elevatedHost = FakeHost();
    c = AgentController(
      host: host,
      elevatedHost: elevatedHost,
      mirror: StateMirror(home.path),
      resolveBinary: () => 'fake/tether-agent',
    );
    c.state.relay = 'ws://127.0.0.1:8091';
  });

  tearDown(() {
    c.dispose();
    home.deleteSync(recursive: true);
  });

  test('config -> starting -> pairing -> retrying -> pairing -> paired -> stopping -> stopped', () async {
    expect(c.state.status, SessionStatus.config);
    await c.start();
    expect(c.state.status, SessionStatus.starting);
    expect(
      host.args,
      containsAllInOrder([
        '-relay',
        'ws://127.0.0.1:8091',
        '-mode',
        'shell',
        '-ttl',
        '2h',
      ]),
    );
    expect(host.args, isNot(contains('-policy')));
    expect(host.args, isNot(contains('-confirm-stdio')));
    expect(host.args, containsAllInOrder(['-pair-ttl', '5m']));

    host.emit('  PAIR CODE:  ABCD-1234');
    await Future<void>.delayed(Duration.zero);
    expect(c.state.status, SessionStatus.pairing);
    expect(c.state.pairCode, 'ABCD-1234');

    host.emit('[pair] relay unreachable: i/o timeout (retry in 3s)');
    await Future<void>.delayed(Duration.zero);
    expect(c.state.status, SessionStatus.retrying);

    host.emit('  PAIR CODE:  EFGH-5678');
    await Future<void>.delayed(Duration.zero);
    expect(c.state.status, SessionStatus.pairing);

    host.emit('[paired] session 9f3a2b established');
    await Future<void>.delayed(Duration.zero);
    expect(c.state.status, SessionStatus.paired);
    expect(c.state.sid, '9f3a2b');

    c.stop();
    expect(c.state.status, SessionStatus.stopping);
    expect(host.killed, isTrue);

    host.exitWith(0);
    await Future<void>.delayed(Duration.zero);
    expect(c.state.status, SessionStatus.stopped);
  });

  test(
    'relay repair immediately leaves paired and follows the new session',
    () async {
      await c.start();
      host.emit('[paired] session old-sid established');
      await Future<void>.delayed(Duration.zero);
      expect(c.state.status, SessionStatus.paired);

      host.emit(
        '[session] session ended (reason=session_closed): re-pair required — re-pairing in 1s',
      );
      await Future<void>.delayed(Duration.zero);
      expect(c.state.status, SessionStatus.retrying);

      host.emit('  PAIR CODE:  EFGH-5678');
      await Future<void>.delayed(Duration.zero);
      expect(c.state.status, SessionStatus.pairing);
      host.emit('[paired] session new-sid established');
      await Future<void>.delayed(Duration.zero);
      expect(c.state.status, SessionStatus.paired);
      expect(c.state.sid, 'new-sid');
    },
  );

  test('unexpected exit becomes error', () async {
    await c.start();
    host.emit('  PAIR CODE:  ABCD-1234');
    await Future<void>.delayed(Duration.zero);
    host.exitWith(3);
    await Future<void>.delayed(Duration.zero);
    expect(c.state.status, SessionStatus.error);
    expect(c.state.errorText, contains('code=3'));
  });

  test('invalid relay never spawns', () async {
    c.state.relay = 'http://nope';
    await c.start();
    expect(c.state.status, SessionStatus.config);
    expect(c.configError, isNotNull);
    expect(host.args, isEmpty);
  });

  test('missing binary reports a build hint', () async {
    final c2 = AgentController(
      host: FakeHost(),
      mirror: StateMirror(home.path),
      resolveBinary: () => null,
    );
    c2.state.relay = 'ws://127.0.0.1:8091';
    await c2.start();
    expect(c2.binaryError, contains('go build'));
    c2.dispose();
  });

  test('pair TTL from the agent overrides the configured window', () async {
    c.state.pairTtlText = '12m';
    await c.start();
    expect(host.args, containsAllInOrder(['-pair-ttl', '12m']));
    expect(c.state.pairTtl, const Duration(minutes: 12));

    host.emit('  PAIR CODE:  ABCD-1234');
    await Future<void>.delayed(Duration.zero);
    host.emit('  valid 30m0s; a fresh code prints if it expires');
    await Future<void>.delayed(Duration.zero);
    expect(c.state.pairTtl, const Duration(minutes: 30));
    expect(c.pairLeft, greaterThan(const Duration(minutes: 29)));
  });

  test('countdowns clamp at zero', () async {
    await c.start();
    host.emit('  PAIR CODE:  ABCD-1234');
    await Future<void>.delayed(Duration.zero);
    expect(c.pairLeft, greaterThan(Duration.zero));
    c.state.pairExpiresAt = DateTime.now().subtract(const Duration(minutes: 1));
    expect(c.pairLeft, Duration.zero);
    c.state.startedAt = DateTime.now().subtract(const Duration(hours: 5));
    c.state.ttl = const Duration(hours: 2);
    expect(c.ttlLeft, Duration.zero);
  });

  test('the privilege choice picks the host that runs the session', () async {
    c.state.privilege = 'admin';
    await c.start();

    expect(elevatedHost.args, isNotEmpty);
    expect(host.args, isEmpty);
    expect(c.state.elevated, isTrue);

    // Back to the current user on the next run: the piped host takes over and
    // the session reports the identity it actually runs with.
    elevatedHost.exitWith(0);
    await Future<void>.delayed(Duration.zero);
    c.backToConfig();
    c.state.privilege = 'user';
    await c.start();

    expect(host.args, isNotEmpty);
    expect(c.state.elevated, isFalse);
  });

  test('filtering never drops history', () async {
    await c.start();
    host.emit(
      '2026-12-05T10:00:00Z EXEC screen id=a level=1 bytes=10 sha=x 100x100 monitor=0 dur=1ms',
    );
    host.emit('  cmd: echo hi');
    await Future<void>.delayed(Duration.zero);
    final all = c.logs.length;
    c.setFilter('screen');
    expect(c.filteredLogs.length, lessThan(all));
    expect(c.logs.length, all);
    c.setFilter('all');
    expect(c.filteredLogs.length, all);
  });

  test('state mirror writes ui-state.json and ui-comm.log', () async {
    await c.start();
    host.emit('  PAIR CODE:  ABCD-1234');
    await Future<void>.delayed(Duration.zero);
    final state = File('${home.path}/ui-state.json');
    expect(state.existsSync(), isTrue);
    expect(state.readAsStringSync(), contains('ABCD-1234'));
    expect(File('${home.path}/ui-comm.log').existsSync(), isTrue);
  });
}
