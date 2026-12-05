import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../theme.dart';

/// Transient notice pinned to the bottom-right corner of the window.
///
/// Shows each new [error] value for three seconds; the ✕ in the toast's
/// top-right corner dismisses it early. [clear] is expected to drop the error
/// from its source so the same message can show again on the next attempt.
class ErrorToast extends StatefulWidget {
  const ErrorToast({super.key, required this.source, required this.error, required this.clear});

  final Listenable source;
  final String? Function() error;
  final VoidCallback clear;

  @override
  State<ErrorToast> createState() => _ErrorToastState();
}

class _ErrorToastState extends State<ErrorToast> {
  String? _message;
  Timer? _timer;

  @override
  void initState() {
    super.initState();
    widget.source.addListener(_sync);
    _sync();
  }

  @override
  void didUpdateWidget(ErrorToast old) {
    super.didUpdateWidget(old);
    if (old.source != widget.source) {
      old.source.removeListener(_sync);
      widget.source.addListener(_sync);
      _sync();
    }
  }

  @override
  void dispose() {
    widget.source.removeListener(_sync);
    _timer?.cancel();
    super.dispose();
  }

  void _sync() {
    final e = widget.error();
    if (e == null || e == _message) return;
    _timer?.cancel();
    _timer = Timer(const Duration(seconds: 3), _dismiss);
    setState(() => _message = e);
  }

  void _dismiss() {
    _timer?.cancel();
    _timer = null;
    widget.clear();
    if (mounted) setState(() => _message = null);
  }

  @override
  Widget build(BuildContext context) {
    final message = _message;
    if (message == null) return const SizedBox.shrink();
    return Container(
      key: const Key('toast'),
      constraints: const BoxConstraints(maxWidth: 380),
      padding: const EdgeInsets.fromLTRB(14, 10, 10, 12),
      decoration: BoxDecoration(
        color: const Color(0xFF2A0F17),
        border: Border.all(color: C.red),
        borderRadius: BorderRadius.circular(6),
      ),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Flexible(
            child: Text(message,
                key: const Key('toast-message'), style: C.sansStyle(size: 12.5, color: C.red)),
          ),
          const SizedBox(width: 10),
          GestureDetector(
            key: const Key('toast-close'),
            onTap: _dismiss,
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 4, vertical: 1),
              child: Text('✕', style: C.sansStyle(size: 12, color: C.dim)),
            ),
          ),
        ],
      ),
    );
  }
}
