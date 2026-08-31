package app.cairnfield.mobile

import java.net.URI

internal object AndroidBackNavigation {
    /**
     * When the WebView history is exhausted on any internal page (a note, a
     * directly opened attachment such as a video, etc.), back should return
     * to the notes root instead of closing the activity. At the root itself
     * back falls through to the activity so it can close.
     */
    fun fallbackUrl(serverOrigin: String, currentUrl: String?): String? {
        if (currentUrl.isNullOrBlank()) return null
        val location = CairnfieldPrefs.internalLocation(serverOrigin, currentUrl) ?: return null
        val basePath = CairnfieldPrefs.basePath(serverOrigin)
        val appPath = if (basePath.isEmpty()) location else location.removePrefix(basePath)
        val appPathOnly = appPath.substringBefore('?').substringBefore('#')
        if (appPathOnly.isEmpty() || appPathOnly == "/") return null
        return CairnfieldPrefs.resolveInternalUrl(serverOrigin, "/")
    }
}
