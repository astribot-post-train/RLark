# ADDRESS PORT SECONDS: one TCP connection a second; prints how many did not get an answer (refused is an answer).
lost=0
for _ in $(seq "$3"); do
  timeout 1 bash -c "echo > /dev/tcp/$1/$2" 2>&1 | grep -q -v refused && lost=$((lost + 1))
  sleep 1
done
echo "$lost of $3 lost"
