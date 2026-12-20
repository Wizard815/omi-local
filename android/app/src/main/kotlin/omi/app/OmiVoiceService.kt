package omi.app

import android.content.Intent
import android.os.Bundle
import android.service.voice.VoiceInteractionService
import android.service.voice.VoiceInteractionSession
import android.service.voice.VoiceInteractionSessionService
import android.speech.RecognitionService

/**
 * These let Android list Omi under Settings → Apps → Default apps → Digital
 * assistant app. Then the assist gesture (hold the power or home button, or
 * swipe from a corner) opens Omi's Ask screen. Omi only answers questions; it
 * doesn't read the screen or drive other apps.
 */
class OmiVoiceService : VoiceInteractionService()

class OmiSessionService : VoiceInteractionSessionService() {
    override fun onNewSession(args: Bundle?): VoiceInteractionSession = object : VoiceInteractionSession(this) {
        override fun onShow(args: Bundle?, showFlags: Int) {
            super.onShow(args, showFlags)
            startAssistantActivity(Intent(context, AssistActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            hide()
        }
    }
}

/** Android needs a recognizer with an assistant; Omi's says it can't. */
class OmiRecognitionService : RecognitionService() {
    override fun onStartListening(intent: Intent?, listener: Callback?) {
        listener?.error(android.speech.SpeechRecognizer.ERROR_CLIENT)
    }
    override fun onCancel(listener: Callback?) {}
    override fun onStopListening(listener: Callback?) {}
}
