#include <stdio.h>
#include "output/generated.h"

int main(void) {
	printf("magic=%d\n", GENERATED_MAGIC);
	return 0;
}
