#include <stdio.h>
#include "sdk.h"

int main(void) {
    printf("boot:%d\n", sdk_mode());
    return 0;
}
