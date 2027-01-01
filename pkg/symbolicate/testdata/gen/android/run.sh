set -e
cd /w
rm -rf classes out && mkdir classes out
javac -g -d classes src/com/example/shop/*.java
(cd classes && jar cf ../in.jar .)
java -cp r8.jar com.android.tools.r8.R8 --release --classfile --lib "$JAVA_HOME" --pg-conf rules.pro --pg-map-output out/mapping.txt --output out/app.jar in.jar
java -cp out/app.jar com.example.shop.Main > out/stdout.txt 2> out/stack.txt || true
java -cp r8.jar com.android.tools.r8.retrace.Retrace out/mapping.txt out/stack.txt > out/retraced.txt 2>&1 || true
java -cp r8.jar com.android.tools.r8.retrace.Retrace --verbose out/mapping.txt out/stack.txt > out/retraced_verbose.txt 2>&1 || true
