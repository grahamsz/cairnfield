package app.cairnfield.mobile

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class AndroidBackNavigationTest {
    private val origin = "https://notes.example.test"

    @Test
    fun notePageFallsBackToTheNotesRoot() {
        assertEquals(
            "$origin/",
            AndroidBackNavigation.fallbackUrl(origin, "$origin/notes/42/my-note")
        )
        assertEquals(
            "$origin/",
            AndroidBackNavigation.fallbackUrl(origin, "$origin/notes/42/my-note?edit=1")
        )
    }

    @Test
    fun directlyOpenedFilesAndOtherInternalPagesFallBackToTheRoot() {
        assertEquals(
            "$origin/",
            AndroidBackNavigation.fallbackUrl(origin, "$origin/api/files/42/video.mp4")
        )
        assertEquals(
            "$origin/",
            AndroidBackNavigation.fallbackUrl(origin, "$origin/folders/projects")
        )
    }

    @Test
    fun internalPagesFallBackUnderBasePath() {
        val baseOrigin = "https://notes.example.test/cairnfield"

        assertEquals(
            "$baseOrigin/",
            AndroidBackNavigation.fallbackUrl(baseOrigin, "$baseOrigin/notes/42/my-note")
        )
        assertEquals(
            "$baseOrigin/",
            AndroidBackNavigation.fallbackUrl(baseOrigin, "$baseOrigin/api/files/42/video.mp4")
        )
        assertNull(AndroidBackNavigation.fallbackUrl(baseOrigin, "$baseOrigin/"))
    }

    @Test
    fun rootAndForeignPagesDoNotOverrideNormalActivityBack() {
        assertNull(AndroidBackNavigation.fallbackUrl(origin, "$origin/"))
        assertNull(AndroidBackNavigation.fallbackUrl(origin, origin))
        assertNull(
            AndroidBackNavigation.fallbackUrl(origin, "https://other.example.test/notes/42/my-note")
        )
        assertNull(AndroidBackNavigation.fallbackUrl(origin, null))
    }
}
