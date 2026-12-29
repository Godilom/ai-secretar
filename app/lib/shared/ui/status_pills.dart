import 'package:material_ui/material_ui.dart';

import '../i18n/formatters.dart';
import '../theme/app_theme.dart';
import '../theme/app_tokens.dart';

class StatusPill extends StatelessWidget {
  const StatusPill(this.status, {super.key, this.isEn = false});

  final String status;
  final bool isEn;

  @override
  Widget build(BuildContext context) {
    final (bg, fg) = statusColors(context, status);
    final busy =
        status == 'drafting' || status == 'sending' || status == 'running';
    return Pill(
      label: statusLabel(status, isEn: isEn),
      bg: bg,
      fg: fg,
      leading: busy
          ? SizedBox(
              width: 10,
              height: 10,
              child: CircularProgressIndicator(strokeWidth: 1.5, color: fg),
            )
          : null,
    );
  }
}

class Pill extends StatelessWidget {
  const Pill({
    super.key,
    required this.label,
    required this.bg,
    required this.fg,
    this.leading,
  });

  final String label;
  final Color bg;
  final Color fg;
  final Widget? leading;

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
      decoration: BoxDecoration(color: bg, borderRadius: AppRadii.pill),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (leading != null) ...[leading!, const SizedBox(width: 5)],
          Flexible(
            child: Text(
              label,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(
                color: fg,
                fontSize: 11.5,
                fontWeight: FontWeight.w600,
                letterSpacing: 0.1,
              ),
            ),
          ),
        ],
      ),
    );
  }
}

class UrgentPill extends StatelessWidget {
  const UrgentPill({super.key, this.isEn = false});

  final bool isEn;

  @override
  Widget build(BuildContext context) {
    final (bg, fg) = statusColors(context, 'error');
    return Pill(
      label: isEn ? 'Urgent' : 'Срочно',
      bg: bg,
      fg: fg,
      leading: Icon(Icons.bolt, size: 12, color: fg),
    );
  }
}

String senderName(String from) {
  final f = from.trim();
  final lt = f.indexOf('<');
  if (lt > 0) {
    final name = f.substring(0, lt).trim().replaceAll('"', '');
    if (name.isNotEmpty) return name;
  }
  final addr = senderAddress(f);
  final at = addr.indexOf('@');
  return at > 0 ? addr.substring(0, at) : addr;
}

String senderAddress(String from) {
  final m = RegExp(r'<([^>]+)>').firstMatch(from);
  return (m?[1] ?? from).trim();
}

const _avatarHues = [
  Color(0xFF4338CA),
  Color(0xFF0E7490),
  Color(0xFF047857),
  Color(0xFFB45309),
  Color(0xFFBE185D),
  Color(0xFF6D28D9),
  Color(0xFF1D4ED8),
  Color(0xFF4D7C0F),
];

class SenderAvatar extends StatelessWidget {
  const SenderAvatar({
    super.key,
    required this.from,
    this.suspicious = false,
    this.size = 40,
  });

  final String from;
  final bool suspicious;
  final double size;

  @override
  Widget build(BuildContext context) {
    final (errBg, errFg) = statusColors(context, 'error');
    if (suspicious) {
      return CircleAvatar(
        radius: size / 2,
        backgroundColor: errBg,
        child: Icon(Icons.gpp_maybe, color: errFg, size: size * 0.52),
      );
    }
    final addr = senderAddress(from).toLowerCase();
    final hue =
        _avatarHues[addr.codeUnits.fold(0, (a, b) => a + b) %
            _avatarHues.length];
    final name = senderName(from);
    return CircleAvatar(
      radius: size / 2,
      backgroundColor: hue.withValues(alpha: 0.14),
      child: Text(
        name.isEmpty ? '?' : name.characters.first.toUpperCase(),
        style: TextStyle(
          color: hue,
          fontWeight: FontWeight.w700,
          fontSize: size * 0.38,
        ),
      ),
    );
  }
}
