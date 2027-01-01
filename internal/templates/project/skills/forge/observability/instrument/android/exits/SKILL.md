---
name: observability/instrument/android/exits
description: Report an Android app's process exits and native crashes to `forge obs` — ApplicationExitInfo (getHistoricalProcessExitReasons) as one app.exit record per exit, crash-free exits per build, setProcessStateSummary for the build that exited, ANRs and low-memory kills, and the tombstone of a native (NDK) crash read from traceInputStream with no protobuf dependency, so its backtrace resolves through the build's unstripped libraries.
emit: both
applies: any
---

# Android exits: ApplicationExitInfo

The agent set-up, its crash handler and filing a build's symbols are in
`observability/instrument/android`. That handler never sees a native crash, an
ANR, or the system killing the app. Android records every exit of the app's
process, and forge counts them per build as **crash-free exits**, the Android
twin of MetricKit's on iOS: a `crash`, `crash_native`, `anr` or
`initialization_failure` exit is a crash; the user's and the system's
(`low_memory`, `user_requested`, ...) are not.

```kotlin
object AppExits {
    private const val PREFS = "app_exits"

    // At every launch, before anything else can crash: record this process's
    // build, so the exit reported at the NEXT launch names it.
    fun recordBuild(context: Context) {
        if (Build.VERSION.SDK_INT >= 30) {
            context.getSystemService(ActivityManager::class.java)
                .setProcessStateSummary(BuildConfig.VERSION_CODE.toString().toByteArray())
        }
    }

    // Then report every exit not reported yet, oldest first. A native crash
    // carries its tombstone (Android 12+): its crashing thread's backtrace
    // resolves to source once the build's unstripped libraries are filed.
    fun report(context: Context, logger: io.opentelemetry.api.logs.Logger) {
        if (Build.VERSION.SDK_INT < 30) return
        val prefs = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
        val last = prefs.getLong("last", 0L)
        val exits = context.getSystemService(ActivityManager::class.java)
            .getHistoricalProcessExitReasons(context.packageName, 0, 0)
            .filter { it.timestamp > last }
            .sortedBy { it.timestamp }
        for (e in exits) {
            val reason = reasonName(e.reason)
            val crash = reason in setOf("crash", "crash_native", "anr", "initialization_failure")
            val attributes = Attributes.builder()
                .put("event.name", "app.exit")
                .put("app.exit.reason", reason)
                .put("app.exit.importance", e.importance.toLong())
            e.processStateSummary?.let { attributes.put("app.exit.build", String(it)) }
            val native = if (e.reason == ApplicationExitInfo.REASON_CRASH_NATIVE && Build.VERSION.SDK_INT >= 31)
                runCatching { e.traceInputStream?.use { Tombstone.read(it.readBytes()) } }.getOrNull()
            else null
            if (native != null) {
                // Grouped by where it crashed, not pinned by error.group.
                attributes.put("exception.type", native.type)            // SIGSEGV, SIGABRT
                    .put("exception.message", native.message)
                    .put("exception.stacktrace", native.stacktrace)
            } else {
                attributes.put("error.group", "exit.$reason")
            }
            logger.logRecordBuilder()
                .setTimestamp(e.timestamp, TimeUnit.MILLISECONDS)
                .setSeverity(if (crash) Severity.ERROR else Severity.INFO)  // never FATAL: not this session's crash
                .setBody(if (crash) "process exited: $reason" else "process exited")
                .setAllAttributes(attributes.build())
                .emit()
        }
        exits.lastOrNull()?.let { prefs.edit().putLong("last", it.timestamp).apply() }
    }

    private fun reasonName(r: Int) = when (r) {
        ApplicationExitInfo.REASON_EXIT_SELF -> "exit_self"
        ApplicationExitInfo.REASON_SIGNALED -> "signaled"
        ApplicationExitInfo.REASON_LOW_MEMORY -> "low_memory"
        ApplicationExitInfo.REASON_CRASH -> "crash"
        ApplicationExitInfo.REASON_CRASH_NATIVE -> "crash_native"
        ApplicationExitInfo.REASON_ANR -> "anr"
        ApplicationExitInfo.REASON_INITIALIZATION_FAILURE -> "initialization_failure"
        ApplicationExitInfo.REASON_USER_REQUESTED -> "user_requested"
        ApplicationExitInfo.REASON_USER_STOPPED -> "user_stopped"
        else -> r.toString()   // a number is read as well
    }
}
```

Log **every** exit, not only the failures: crash-free exits divides crashes by
all of them. An exit record is an exit of the process that exited, counted
for the build in `app.exit.build` (the reporting build when an exit predates
`recordBuild`); it never marks the reporting session crashed and is never an
error of the reporting build. Native crashes and ANRs are also ERROR issues:
an ANR grouped by `error.group` (`exit.anr`), a native crash with a tombstone
by its signal until the build's libraries are filed, then by its first
in-app native frames (`forge obs issue <id>` shows them); one without
(Android 11) by `exit.crash_native`.

`Tombstone` reads the protobuf `traceInputStream` hands over (AOSP
`system/core/debuggerd/proto/tombstone.proto`) with no protobuf dependency,
and renders the crashing thread's frames exactly as debuggerd prints them:

```kotlin
import java.util.Locale

object Tombstone {
    class NativeCrash(val type: String, val message: String, val stacktrace: String)

    fun read(bytes: ByteArray): NativeCrash? {
        var tid = 0L
        var signal = ""
        var code = ""
        var abort = ""
        val threads = HashMap<Long, ByteArray>()
        Proto(bytes).forEach { field, v ->
            when (field) {
                6 -> tid = v.number                                  // tid
                10 -> Proto(v.bytes).forEach { f, s ->               // signal_info
                    when (f) {
                        2 -> signal = s.text                         // SIGSEGV
                        4 -> code = s.text                           // SEGV_MAPERR
                    }
                }
                14 -> abort = v.text                                 // abort_message
                16 -> {                                              // threads: map<uint32, Thread>
                    var id = 0L
                    var thread: ByteArray? = null
                    Proto(v.bytes).forEach { f, e ->
                        when (f) {
                            1 -> id = e.number
                            2 -> thread = e.bytes
                        }
                    }
                    thread?.let { threads[id] = it }
                }
            }
        }
        val crashed = threads[tid] ?: return null
        val text = StringBuilder()
        var index = 0
        Proto(crashed).forEach { field, v ->
            if (field != 4) return@forEach                           // current_backtrace
            var pc = 0L
            var function = ""
            var offset = 0L
            var file = ""
            var mapOffset = 0L
            var buildId = ""
            Proto(v.bytes).forEach { f, x ->
                when (f) {
                    1 -> pc = x.number                               // rel_pc
                    4 -> function = x.text
                    5 -> offset = x.number
                    6 -> file = x.text
                    7 -> mapOffset = x.number
                    8 -> buildId = x.text
                }
            }
            text.append(String.format(Locale.ROOT, "#%02d pc %016x  %s", index++, pc, file))
            if (mapOffset != 0L) text.append(String.format(Locale.ROOT, " (offset 0x%x)", mapOffset))
            if (function.isNotEmpty()) text.append(" (").append(function).append('+').append(offset).append(')')
            if (buildId.isNotEmpty()) text.append(" (BuildId: ").append(buildId).append(')')
            text.append('\n')
        }
        if (index == 0) return null
        val what = if (code.isNotEmpty()) "$signal ($code)" else signal
        val message = listOf(what, abort).filter { it.isNotBlank() }.joinToString(": ")
        return NativeCrash(signal.ifEmpty { "native crash" }, message, text.toString())
    }

    // Just enough protobuf to walk a message: each field's number and its
    // value, a varint or a length-delimited string or message.
    private class Proto(private val b: ByteArray) {
        class Value(val number: Long, val bytes: ByteArray) {
            val text get() = String(bytes, Charsets.UTF_8)
        }

        fun forEach(each: (Int, Value) -> Unit) {
            var p = 0
            fun varint(): Long {
                var result = 0L
                var shift = 0
                while (true) {
                    val x = b[p++].toInt()
                    result = result or ((x and 0x7f).toLong() shl shift)
                    if ((x and 0x80) == 0) return result
                    shift += 7
                }
            }
            while (p < b.size) {
                val key = varint()
                val field = (key ushr 3).toInt()
                when ((key and 7).toInt()) {
                    0 -> each(field, Value(varint(), EMPTY))
                    1 -> p += 8
                    2 -> {
                        val n = varint().toInt()
                        each(field, Value(0, b.copyOfRange(p, p + n)))
                        p += n
                    }
                    5 -> p += 4
                    else -> return
                }
            }
        }

        companion object {
            val EMPTY = ByteArray(0)
        }
    }
}
```

The pcs are what debuggerd printed (a caller's already moved back onto its
call), so forge resolves them as `ndk-stack` does. Logcat's own backtrace
(`#00 pc …  …/libshop.so (…) (BuildId: …)`) is the same text, if you report
native crashes some other way.
