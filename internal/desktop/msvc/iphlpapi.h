// clang with the Microsoft SDK needs the Windows types before IP Helper.
// Only on the include path of the Windows cgo race build.
#include <winsock2.h>
#include_next <iphlpapi.h>
