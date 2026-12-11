package io.github.xattribution.muster.core

import kotlinx.coroutines.CoroutineDispatcher

/** Where blocking network and file reads run. */
internal expect val ioDispatcher: CoroutineDispatcher
