#include <stdio.h>
#include "sdk.h"

int main(void) {
    printf("app:%d\n", sdk_mode());
    return 0;
}
