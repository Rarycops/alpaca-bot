code = open(r'D:\Projects\alpaca-bot\gen_src.txt').read()
open(r'D:\Projects\alpaca-bot\src\backtest\supertrend.go','w',newline='\n').write(code)
print('done')
