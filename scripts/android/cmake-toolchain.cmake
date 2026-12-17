# Minimal Android NDK clang toolchain for static C libraries (trimmed local NDK).
# bootstrap.ps1 copies this file to <dev-dir>/toolchains-android-clang.cmake so that
# the relative NDK paths below resolve against the local .android-dev directory.
set(CMAKE_SYSTEM_NAME Linux)
set(CMAKE_SYSTEM_PROCESSOR "${ANDROID_ARCH}" CACHE STRING "" FORCE)
set(NDK_PREBUILT "${CMAKE_CURRENT_LIST_DIR}/ndk/toolchains/llvm/prebuilt/windows-x86_64")
set(CMAKE_C_COMPILER "${NDK_PREBUILT}/bin/clang.exe")
set(CMAKE_C_COMPILER_TARGET "${ANDROID_TRIPLE}")
set(CMAKE_C_FLAGS_INIT "--sysroot=${NDK_PREBUILT}/sysroot -fPIC")
set(CMAKE_POSITION_INDEPENDENT_CODE ON CACHE BOOL "" FORCE)
set(CMAKE_AR "${NDK_PREBUILT}/bin/llvm-ar.exe" CACHE FILEPATH "" FORCE)
set(CMAKE_RANLIB "${NDK_PREBUILT}/bin/llvm-ranlib.exe" CACHE FILEPATH "" FORCE)
set(CMAKE_TRY_COMPILE_TARGET_TYPE STATIC_LIBRARY)
set(CMAKE_FIND_ROOT_PATH_MODE_PROGRAM NEVER)
set(CMAKE_FIND_ROOT_PATH_MODE_LIBRARY ONLY)
set(CMAKE_FIND_ROOT_PATH_MODE_INCLUDE ONLY)
